package cc2531

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/decode"
	"github.com/faronov/hwlab/internal/pcap"
	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/cc2531/protocol"
)

const (
	packetStream = "packets"
	// Frames are batched so the sink sees one message per ~50 ms or 64 frames.
	batchMax    = 64
	batchEvery  = 50 * time.Millisecond
	readTimeout = 50 * time.Millisecond
	decodeWait  = 60 * time.Second
)

type capture struct {
	p       *Plugin
	dev     *protocol.Device
	release func()
	channel int
	clock   *pluginsdk.Clock
	cm      *protocol.ClockMap
	timer   *protocol.Timer
	parser  *protocol.Parser
	sink    *pluginsdk.Sink

	pcapPath string
	file     *os.File
	buf      *bufio.Writer
	ng       *pcap.NGWriter
	wallAt   time.Time // wall time matching session time sessAt
	sessAt   int64
	wantDec  bool

	batch    []*pluginv1.Event
	batchAt  time.Time
	tsList   []int64 // session ns per written frame, for mapping decode output back
	crcList  []bool  // CRC-OK state per written frame, parallel to tsList
	identity string  // hex identity response of the dongle
	packets  uint64
	rssiSum  int64
	decoded  uint64
	writeErr error
	runErr   error
	decMeta  string

	done chan struct{}
	res  *pluginv1.StopCaptureResponse
}

// StartCapture implements pluginsdk.Plugin. It configures the radio before
// returning, so a missing or misbehaving device is reported to the caller
// instead of producing an empty capture.
func (p *Plugin) StartCapture(ctx context.Context, req pluginsdk.CaptureRequest, sink *pluginsdk.Sink) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
	if _, ok := req.Config["channel"]; !ok {
		return nil, nil, status.Error(codes.InvalidArgument, "config.channel is required (11-26)")
	}
	ch, wantDec, err := validateConfig(req.Config)
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	entry, err := p.resolve(req.DeviceID)
	if err != nil {
		return nil, nil, err
	}
	release, err := p.acquire(req.DeviceID)
	if err != nil {
		return nil, nil, err
	}
	if p.open == nil {
		release()
		return nil, nil, status.Error(codes.Unavailable, "CC2531 USB opener is not available")
	}
	port, err := p.open(entry, entry.Interface, usb.OpenOptions{})
	if err != nil {
		release()
		return nil, nil, status.Errorf(codes.Unavailable, "open CC2531 %s: %v (is another program holding it? are you in the dialout group?)", req.DeviceID, err)
	}
	// The USB port may have moved between listing and opening.
	if _, err := p.resolve(req.DeviceID); err != nil {
		_ = port.Close()
		release()
		return nil, nil, err
	}
	dev := protocol.New(port, entry.BulkIn)
	fail := func(err error) (pluginsdk.Capture, *pluginsdk.CaptureStart, error) {
		_ = dev.Close(context.Background())
		release()
		return nil, nil, err
	}
	if err := dev.Start(ctx, ch); err != nil {
		return fail(status.Errorf(codes.Unavailable, "start CC2531 sniffer on %s: %v", req.DeviceID, err))
	}
	clock := req.Clock
	if clock == nil {
		clock = pluginsdk.NewClock(0)
	}
	// Only one firmware revision has been tested, so the identity bytes go
	// with the stream and the artifact.
	var identity string
	if id, ok := dev.Identity(); ok {
		identity = id.Hex()
	}
	c := &capture{
		p: p, dev: dev, release: release, channel: ch, identity: identity,
		clock: clock, cm: protocol.NewClockMap(), timer: protocol.NewTimer(), parser: protocol.NewParser(), sink: sink,
		wallAt: time.Now(), sessAt: clock.Now(), wantDec: wantDec, done: make(chan struct{}),
	}
	if req.ArtifactDir != "" {
		if err := os.MkdirAll(req.ArtifactDir, 0o755); err != nil {
			return fail(status.Errorf(codes.Internal, "create artifact directory: %v", err))
		}
		c.pcapPath = filepath.Join(req.ArtifactDir, fmt.Sprintf("cc2531-ch%d.pcapng", ch))
		if c.file, err = os.Create(c.pcapPath); err != nil {
			return fail(status.Errorf(codes.Internal, "create pcapng artifact: %v", err))
		}
		c.buf = bufio.NewWriterSize(c.file, 64<<10)
		desc := fmt.Sprintf("TI CC2531 Packet Sniffer %s, channel %d, timestamps are hwlab session ns", req.DeviceID, ch)
		if c.ng, err = pcap.NewNGWriter(c.buf, "hwlab cc2531", pcap.NGInterface{LinkType: pcap.LinkIEEE802154TAP, Name: fmt.Sprintf("ch%d", ch), Description: desc}); err != nil {
			_ = c.file.Close()
			return fail(status.Errorf(codes.Internal, "initialize pcapng artifact: %v", err))
		}
	}
	go c.run(ctx)
	return c, &pluginsdk.CaptureStart{Streams: []*pluginv1.StreamInfo{{
		StreamId: packetStream, Kind: "packet",
		Attributes: map[string]string{
			"channel":      fmt.Sprint(ch),
			"link_type":    fmt.Sprint(pcap.LinkIEEE802154NoFCS),
			"device_timer": "32-bit counter in 1/32 us ticks with type-1 timestamp-MSB rollover records",
			"clock":        protocol.ClockSource,
			"firmware":     FirmwareTI,
			"identity":     identity,
			"receive_only": "true",
		},
	}}}, nil
}

// Wait implements pluginsdk.Capture.
func (c *capture) Wait() error { <-c.done; return c.runErr }

// Result implements pluginsdk.Capture.
func (c *capture) Result() *pluginv1.StopCaptureResponse { <-c.done; return c.res }

func (c *capture) run(ctx context.Context) {
	defer close(c.done)
	c.runErr = c.readLoop(ctx)
	c.flush(true)
	closeErr := c.dev.Close(context.Background())
	c.release()
	if closeErr != nil {
		c.runErr = errors.Join(c.runErr, fmt.Errorf("close CC2531 sniffer: %w", closeErr))
	}
	if c.runErr != nil {
		c.emitLog("error", fmt.Sprintf("CC2531 capture ended with error: %v", c.runErr))
	}
	st := c.parser.Stats()
	if st.Malformed > 0 {
		c.emitLog("warn", fmt.Sprintf("%d malformed records were discarded", st.Malformed))
	}
	if st.Unknown > 0 {
		c.emitLog("warn", fmt.Sprintf("%d records with unknown type were skipped", st.Unknown))
	}
	if st.BadCRC > 0 {
		c.emitLog("warn", fmt.Sprintf("%d captured frames had the CRC-OK bit clear", st.BadCRC))
	}
	// Flush complete pcapng blocks before decoding; the interface statistics
	// block is appended afterwards so its comment includes the decode status.
	c.flushFile()
	c.decode()
	c.finishFile()
	c.buildResult()
}

func (c *capture) readLoop(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return nil
		}
		b, err := c.dev.Read(ctx, readTimeout)
		rx := time.Now()
		if len(b) > 0 {
			var records []protocol.Record
			ferr := c.parser.Feed(b, func(r protocol.Record) { records = append(records, r) })
			if len(records) > 0 {
				c.onRecords(records, rx)
			}
			if ferr != nil {
				return ferr
			}
		}
		c.tick(rx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, usb.ErrTimeout) {
				continue
			}
			return fmt.Errorf("read CC2531 bulk stream: %w", err)
		}
	}
}

type batchFrame struct {
	frame protocol.Frame
	ext   uint64
	devNs int64
}

// onRecords processes every record from one bulk read. Records from one read
// share one host receive time, so the clock map gets one offset sample for the
// newest frame in the batch; mapping the batch with that offset preserves the
// device-timer differences between frames instead of collapsing them.
func (c *capture) onRecords(records []protocol.Record, rx time.Time) {
	frames := make([]batchFrame, 0, len(records))
	for _, r := range records {
		switch r.Type {
		case protocol.RecordTick:
			c.timer.ObserveTick(r.Tick)
		case protocol.RecordData:
			ext := c.timer.Extend(r.Frame.TimestampTicks)
			frames = append(frames, batchFrame{frame: r.Frame, ext: ext, devNs: protocol.TicksToNs(ext)})
		}
	}
	if len(frames) == 0 {
		return
	}
	devNs := make([]int64, len(frames))
	for i := range frames {
		devNs[i] = frames[i].devNs
	}
	hostNs := c.clock.At(rx)
	tss := c.cm.MapBatchNs(devNs, hostNs)
	for i := range frames {
		c.emitFrame(frames[i].frame, frames[i].ext, hostNs, tss[i], rx)
	}
}

func (c *capture) emitFrame(f protocol.Frame, ext uint64, hostNs, ts int64, rx time.Time) {
	c.packets++
	c.rssiSum += int64(f.RSSI)
	if c.ng != nil && c.writeErr == nil {
		tap := pcap.EncodeTAP15_4(pcap.TAPMeta{Channel: uint16(c.channel), RSSIdBm: float32(f.RSSI), LQI: f.LQI}, f.Data)
		// A bad-CRC frame is kept, but marked in the file itself, so
		// Wireshark and scripts reading the pcapng do not take it for good.
		var flags uint32
		if !f.CRCOK {
			flags = pcap.EPBFlagCRCError
		}
		if err := c.ng.WritePacketFlags(ts, tap, flags); err != nil {
			c.writeErr = err
		} else {
			c.tsList = append(c.tsList, ts)
			c.crcList = append(c.crcList, f.CRCOK)
		}
	}
	if len(c.batch) == 0 {
		c.batchAt = rx
	}
	summary := fmt.Sprintf("ch%d %d B rssi %d dBm lqi %d", c.channel, len(f.Data), f.RSSI, f.LQI)
	if !f.CRCOK {
		summary += " crc bad"
	}
	c.batch = append(c.batch, &pluginv1.Event{TimestampNs: ts, StreamId: packetStream, Payload: &pluginv1.Event_Packet{Packet: &pluginv1.Packet{
		Protocol: "ieee802154", LinkType: pcap.LinkIEEE802154NoFCS, Data: f.Data, RssiDbm: float64(f.RSSI), Lqi: uint32(f.LQI),
		Channel: uint32(c.channel), Summary: summary,
		Attributes: map[string]string{
			"dev_ts_ticks":    fmt.Sprint(f.TimestampTicks),
			"dev_ts_extended": fmt.Sprint(ext),
			"host_rx_ns":      fmt.Sprint(hostNs),
			"latency_ns":      fmt.Sprint(hostNs - ts),
			"seq":             fmt.Sprint(c.packets),
			"crc_ok":          strconv.FormatBool(f.CRCOK),
			"rssi_raw":        fmt.Sprint(f.RSSIRaw),
		}}}})
	if len(c.batch) >= batchMax {
		c.flush(false)
	}
}

func (c *capture) tick(now time.Time) {
	if len(c.batch) > 0 && now.Sub(c.batchAt) >= batchEvery {
		c.flush(false)
	}
}

// flush hands the batch to the sink. A live radio cannot be paused, so a full
// sink drops the batch (counted and reported to the core) instead of blocking;
// the pcap artifact still contains every frame. The final flush blocks briefly.
func (c *capture) flush(final bool) {
	if len(c.batch) == 0 {
		return
	}
	b := c.batch
	c.batch = nil
	if final {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = c.sink.Emit(ctx, b...)
		return
	}
	c.sink.TryEmit(b...)
}

func (c *capture) emitLog(level, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = c.sink.Emit(ctx, &pluginv1.Event{TimestampNs: c.clock.Now(), StreamId: packetStream,
		Payload: &pluginv1.Event_Log{Log: &pluginv1.Log{Level: level, Source: "cc2531", Message: msg}}})
}

func (c *capture) clockMeta() map[string]string {
	meta := protocol.ClockMetadata(c.cm.Stats())
	meta["capture.lost_frames"] = "not measured"
	meta["wall.start_utc"] = c.wallAt.UTC().Format(time.RFC3339Nano)
	meta["session.start_ns"] = fmt.Sprint(c.sessAt)
	return meta
}

func (c *capture) artifactMeta() map[string]string {
	meta := c.clockMeta()
	st := c.parser.Stats()
	meta["channel"] = fmt.Sprint(c.channel)
	meta["link_type"] = fmt.Sprint(pcap.LinkIEEE802154TAP)
	meta["packets"] = fmt.Sprint(c.packets)
	meta["firmware"] = FirmwareTI
	if c.identity != "" {
		meta["device.identity"] = c.identity
	}
	meta["capture.bad_crc_frames"] = fmt.Sprint(st.BadCRC)
	meta["capture.malformed_records"] = fmt.Sprint(st.Malformed)
	meta["capture.unknown_records"] = fmt.Sprint(st.Unknown)
	if c.packets > 0 {
		meta["rssi_mean_dbm"] = fmt.Sprintf("%.1f", float64(c.rssiSum)/float64(c.packets))
	}
	if c.decMeta != "" {
		meta["decode"] = c.decMeta
	}
	return meta
}

// flushFile makes the pcapng blocks written so far visible on disk so tshark
// can read the capture before the final interface statistics block is appended.
func (c *capture) flushFile() {
	if c.file == nil || c.writeErr != nil {
		return
	}
	if err := c.buf.Flush(); err != nil {
		c.writeErr = err
	}
}

func (c *capture) finishFile() {
	if c.file == nil {
		return
	}
	var sb strings.Builder
	meta := c.artifactMeta()
	for _, k := range slices.Sorted(maps.Keys(meta)) {
		fmt.Fprintf(&sb, "%s=%s\n", k, meta[k])
	}
	if c.writeErr == nil {
		c.writeErr = c.ng.Close(c.clock.Now(), c.packets, sb.String())
	}
	if err := c.buf.Flush(); c.writeErr == nil {
		c.writeErr = err
	}
	if err := c.file.Close(); c.writeErr == nil {
		c.writeErr = err
	}
	if c.writeErr != nil {
		c.emitLog("error", fmt.Sprintf("writing %s: %v", c.pcapPath, c.writeErr))
	}
}

// decode runs the optional tshark pass and emits decoded events for every
// frame that is not a bare acknowledgement. Each event carries crc_ok; a
// frame captured with a bad CRC is still decoded, but its summary says so,
// because tshark dissects its corrupt bytes like a good frame. Missing tshark
// is not an error; the reason is recorded in the artifact metadata.
func (c *capture) decode() {
	if c.pcapPath == "" || c.writeErr != nil || !c.wantDec || c.packets == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), decodeWait)
	defer cancel()
	sums, err := c.p.decoder().Summaries(ctx, c.pcapPath)
	if err != nil {
		c.decMeta = "skipped: " + err.Error()
		return
	}
	var evs []*pluginv1.Event
	for _, s := range sums {
		if s.Frame < 1 || s.Frame > len(c.tsList) || strings.HasPrefix(s.Info, "Ack") {
			continue
		}
		top := decode.ProtocolName(s.Protocols)
		crcOK := c.crcList[s.Frame-1]
		summary := s.Info
		if !crcOK {
			summary = "bad CRC: " + summary
		}
		fields, _ := structpb.NewStruct(map[string]any{"frame": float64(s.Frame), "layers": s.Protocols, "crc_ok": crcOK})
		evs = append(evs, &pluginv1.Event{TimestampNs: c.tsList[s.Frame-1], StreamId: packetStream, Payload: &pluginv1.Event_Decoded{
			Decoded: &pluginv1.DecodedProtocolEvent{Protocol: top, Summary: summary, Fields: fields}}})
	}
	c.decoded = uint64(len(evs))
	c.decMeta = fmt.Sprintf("tshark: %d frames decoded, %d events", len(sums), len(evs))
	for len(evs) > 0 {
		n := min(len(evs), 256)
		evsBatch := evs[:n]
		evs = evs[n:]
		ectx, ecancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := c.sink.Emit(ectx, evsBatch...)
		ecancel()
		if err != nil {
			c.decMeta += " (event delivery stopped: " + err.Error() + ")"
			return
		}
	}
}

// clockInfo reports the timing quality. Stamped times are the device timer
// mapped by a minimum-offset estimator, so they are late by the (unknown)
// minimum USB transit and early only by the drift within the horizon of the
// estimator; the late side cannot be bounded without a shared trigger.
func (c *capture) clockInfo() *pluginv1.ClockInfo {
	s := c.cm.Stats()
	note := protocol.ClockNote
	if s.Samples > 0 {
		note += fmt.Sprintf("; host receive minus stamped time was %.1f ms mean, %.1f ms max (not a bound)",
			float64(s.LatencyAvgNs)/1e6, float64(s.LatencyMaxNs)/1e6)
	}
	note += c.cm.EarlyNote(pluginsdk.AssumedDriftPPM)
	ci := &pluginv1.ClockInfo{
		Source:          protocol.ClockSource,
		ResolutionNs:    protocol.ClockResolutionIntNs,
		ErrorMinNs:      -c.cm.EarlyNs(pluginsdk.AssumedDriftPPM),
		ErrorMinBounded: true,
		DriftPpm:        s.DriftPPM,
		Note:            note,
	}
	if s.Samples > 0 {
		ci.JitterNs = s.LatencyMaxNs - s.LatencyMinNs
	}
	return ci
}

func (c *capture) buildResult() {
	st := c.parser.Stats()
	res := &pluginv1.StopCaptureResponse{
		Stats: &pluginv1.CaptureStats{Events: c.packets + c.decoded},
		Clock: c.clockInfo(),
	}
	if st.BadCRC > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d captured frames had the CRC-OK bit clear", st.BadCRC))
	}
	if st.Malformed > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d malformed records were discarded", st.Malformed))
	}
	if st.Unknown > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d records with unknown type were skipped", st.Unknown))
	}
	if c.pcapPath != "" && c.writeErr == nil {
		res.Artifacts = append(res.Artifacts, &pluginv1.ArtifactRef{
			Name: filepath.Base(c.pcapPath), Kind: "pcap",
			MimeType: "application/vnd.tcpdump.pcapng", Path: c.pcapPath, Metadata: c.artifactMeta(),
		})
	}
	c.res = res
}
