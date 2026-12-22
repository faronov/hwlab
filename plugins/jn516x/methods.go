package jn516xplugin

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

// Confirmation tokens (args.confirm / args.confirm_config).
const (
	tokProgram       = "program-flash"
	tokRestore       = "restore-flash"
	tokEraseSectors  = "erase-flash-sectors"
	tokEraseChip     = "erase-flash-chip"
	tokBlind         = "program-without-backup"
	tokEraseEEPROM   = "erase-eeprom"
	tokRestoreEEPROM = "restore-eeprom"
	tokMAC           = "program-otp-mac"

	maxInline  = 4096
	maxMemFile = 64 << 10
)

func spec(c string, d pluginv1.Danger, name, desc, schema string) *pluginv1.MethodSpec {
	return &pluginv1.MethodSpec{Capability: c, Name: name, Description: desc, Danger: d, ArgsSchemaJson: schema}
}

const optProps = `"baud":{"type":"number","enum":[38400,115200,250000,500000,1000000],"description":"UART speed after the bootloader's 38400 Bd start (default 1000000; lower it if the USB-UART adapter cannot)"},` +
	`"timeout_ms":{"type":"number","description":"bound of one answer, default 1000"},` +
	`"bsl_entry":{"type":"string","enum":["manual","dtr-rts","rts-dtr"],"description":"how the chip enters the bootloader (SPI MISO low while RESET_N is released): dtr-rts (default; DTR->MISO, RTS->RESET_N), rts-dtr (swapped) or manual (hold MISO low and reset by hand; lines untouched)"},` +
	`"entry_circuit":{"type":"string","enum":["direct","inverted","crossed"],"description":"direct (default: an asserted line pulls its pin low, adapter wired straight to the module), inverted (one inverting transistor per line) or crossed (two-transistor auto-reset circuit)"},` +
	`"manual_wait_ms":{"type":"number","description":"keep asking for the bootloader this long (0..120000) while you reset the board with MISO held low"},` +
	`"allow_other_chip":{"type":"boolean","description":"drive the lines even though tibsl/esprom identified another chip behind this port"}`

// Info implements pluginsdk.Plugin.
func (p *Plugin) Info() *pluginv1.PluginInfo {
	safe, confirm := pluginv1.Danger_DANGER_SAFE, pluginv1.Danger_DANGER_CONFIRM
	T, F, M := pluginv1.CapTargetIdentify, pluginv1.CapFlashProgramming, pluginv1.CapMemoryAccess
	obj := func(props string) string { return `{"type":"object","properties":{` + optProps + props + `}}` }
	req := func(r, props string) string {
		return `{"type":"object","required":[` + r + `],"properties":{` + optProps + props + `}}`
	}
	backup := `,"backup":{"type":"string","description":"a FlashProgramming.backup .bin of this chip (required)"}`
	image := `,"path":{"type":"string","description":"NXP .bin (4-byte firmware id + image, checked against the chip) or a raw flash image"},"data":{"type":"string","description":"hex bytes instead of path"},"format":{"type":"string","enum":["auto","raw"],"description":"raw: write the file as-is at address"}`
	return &pluginv1.PluginInfo{
		Id: "jn516x", Name: "NXP JN516x serial bootloader (UART)", Vendor: "hwlab", Version: "0.1.0",
		Capabilities: caps(map[string]string{"validated": "synthetic"}),
		Methods: []*pluginv1.MethodSpec{
			spec(T, safe, "identify", "enter the bootloader (per bsl_entry), synchronize at 38400 Bd, switch to baud and identify: chip id (JN5169, JN5168/JN5164/JN5161), bootloader version, flash/RAM/EEPROM size from the index sector, factory and customer MAC, customer settings (code read protection, JTAG, brown-out), flash id. Read only; the chip stays in the bootloader until FlashProgramming.reset", obj("")),
			spec(F, safe, "info", "identity plus flash geometry (32 KiB sectors), what modification needs (tokens, backup) and whether NXP's flash programmer extension for EEPROM/OTP access is present. Read only", obj("")),
			spec(M, safe, "read", "RAM_READ of the memory map: RAM and the index sector words (settings, MACs); other addresses need allow_peripheral=true. Max 4096 bytes inline or 64 KiB to a new file with path",
				req(`"address","length"`, `,"address":{},"length":{"type":"number"},"path":{"type":"string"},"allow_peripheral":{"type":"boolean"}`)),
			spec(F, safe, "read", "read flash (space=flash, default: from address, default 0, length default the whole flash) or the data EEPROM (space=eeprom: needs the flash programmer extension) and check it with a second read; max 4096 bytes inline, else to a new file with path",
				obj(`,"space":{"type":"string","enum":["flash","eeprom"]},"address":{},"length":{"type":"number"},"path":{"type":"string"}`)),
			spec(F, safe, "verify", "compare flash with an image (path or hex data; an NXP .bin is checked against the chip and its 4-byte firmware id stripped) by reading it back; never writes",
				obj(`,"address":{}`+image)),
			spec(F, safe, "backup", "read the whole flash twice and require identical SHA-256; with eeprom=auto (default) also the EEPROM (PDM) twice when the flash programmer extension is present (eeprom=true requires it, false skips it); store 0600 files with a manifest bound to the chip id, factory MAC and flash size; default dir $HWLAB_HOME/artifacts/jn516x-flash. Never writes flash or EEPROM",
				obj(`,"dir":{"type":"string"},"eeprom":{"enum":["auto","true","false",true,false],"description":"auto (default): include the EEPROM when the extension is present"}`)),
			spec(F, confirm, "erase", "mode=sectors (default): erase the 32 KiB sectors covering [address, address+length), confirm=\""+tokEraseSectors+"\"; mode=chip: erase the whole flash, confirm=\""+tokEraseChip+"\"; mode=eeprom: erase the whole data EEPROM (all PDM records: network keys, frame counters) through the extension, confirm=\""+tokEraseEEPROM+"\" and a backup that includes the EEPROM. The index sector is never erased. Requires backup=",
				req(`"confirm","backup"`, `,"mode":{"type":"string","enum":["sectors","chip","eeprom"]},"address":{},"length":{"type":"number"},"confirm":{"type":"string","enum":["`+tokEraseSectors+`","`+tokEraseChip+`","`+tokEraseEEPROM+`"]}`+backup)),
			spec(F, confirm, "program", "program an image at address (default 0): with erase=sectors (default) only the 32 KiB sectors whose content changes are erased and rewritten, highest first, every other byte (data sectors past the image, the EEPROM, the index sector) is kept, and each sector is read back; erase=chip erases the whole flash first like NXP's programmer (everything outside the image is lost; needs confirm_config=\""+tokEraseChip+"\"). dry_run=true plans without writing. reset_after=true starts the application. write_only=true with erase=chip and confirm_config=\""+tokBlind+"\" programs a read-protected part (level 1) without backup and read back. Requires confirm=\""+tokProgram+"\" and otherwise backup=",
				obj(`,"address":{}`+image+`,"erase":{"type":"string","enum":["sectors","chip"]},"confirm":{"type":"string","enum":["`+tokProgram+`"]},"confirm_config":{"type":"string","enum":["`+tokEraseChip+`","`+tokBlind+`"]},"write_only":{"type":"boolean"},"dry_run":{"type":"boolean"},"reset_after":{"type":"boolean"}`+backup)),
			spec(F, confirm, "restore", "rewrite every flash sector that differs from a backup of this chip (path or backup) and read it back; include_eeprom=true also writes the backup's EEPROM (confirm_config=\""+tokRestoreEEPROM+"\"). Restoring an old Zigbee PDM rolls back frame counters: never restore onto a device that joined a network since. Requires confirm=\""+tokRestore+"\"",
				obj(`,"path":{"type":"string"},"erase":{"type":"string","enum":["sectors","chip"]},"include_eeprom":{"type":"boolean"},"confirm":{"type":"string","enum":["`+tokRestore+`"]},"confirm_config":{"type":"string","enum":["`+tokRestoreEEPROM+`","`+tokEraseChip+`"]},"dry_run":{"type":"boolean"},"reset_after":{"type":"boolean"}`+backup)),
			spec(F, confirm, "reset", "leave the bootloader: release the program pin and send RESET (with wired lines a RESET_N pulse follows if the request is not answered); the chip boots its flash image (manual: release MISO first)", obj("")),
			spec(F, confirm, "mac_write", "program the customer MAC (index sector page 5 word 7, ONE-TIME PROGRAMMABLE: it can never be changed or erased again) through the flash programmer extension; only when that word is still blank. dry_run=true shows the request. Requires confirm=\""+tokMAC+"\"",
				req(`"mac"`, `,"mac":{"type":"string","description":"8-byte EUI-64, e.g. 00:15:8D:00:12:34:56:78"},"confirm":{"type":"string","enum":["`+tokMAC+`"]},"dry_run":{"type":"boolean"}`)),
		},
	}
}

var methods = map[string]bool{}

func init() {
	for _, m := range (*Plugin)(nil).Info().Methods {
		methods[m.Capability+"."+m.Name] = true
	}
}

func argErr(err error) error { return status.Error(codes.InvalidArgument, err.Error()) }

func optNumber(a map[string]any, key string) (float64, bool, error) {
	v, ok := a[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case string:
		n, err := strconv.ParseUint(strings.TrimSpace(x), 0, 32)
		if err != nil {
			return 0, false, fmt.Errorf("%s %q: want a number", key, x)
		}
		f = float64(n)
	default:
		return 0, false, fmt.Errorf("%s: want a number, got %v", key, v)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false, fmt.Errorf("%s must be finite", key)
	}
	return f, true, nil
}

func optBool(a map[string]any, key string) (bool, error) {
	v, ok := a[key]
	if !ok || v == nil {
		return false, nil
	}
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		if b, err := strconv.ParseBool(x); err == nil {
			return b, nil
		}
	}
	return false, fmt.Errorf("%s: want true or false, got %v", key, v)
}

// u32Arg reads an address-like argument (number or "0x.." string).
func u32Arg(a map[string]any, key string) (uint32, bool, error) {
	f, ok, err := optNumber(a, key)
	if err != nil || !ok {
		return 0, ok, err
	}
	if f < 0 || f != math.Trunc(f) || f > math.MaxUint32 {
		return 0, false, fmt.Errorf("%s %v: want an integer 0..0xFFFFFFFF", key, f)
	}
	return uint32(f), true, nil
}

func tokenIs(a map[string]any, key, want, what string) error {
	if s, _ := a[key].(string); s != want {
		return status.Errorf(codes.PermissionDenied, "%s needs %s=%q", what, key, want)
	}
	return nil
}

func hexData(a map[string]any, key string, max int) ([]byte, error) {
	s, _ := a[key].(string)
	s = strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(s), " ", ""), "0x")
	data, err := hex.DecodeString(s)
	if err != nil || len(data) == 0 {
		return nil, fmt.Errorf("%s: want a non-empty hex string", key)
	}
	if len(data) > max {
		return nil, fmt.Errorf("%s is %d bytes; at most %d", key, len(data), max)
	}
	return data, nil
}

func readFile(a map[string]any, max int) ([]byte, string, error) {
	path, _ := a["path"].(string)
	_, hasData := a["data"]
	switch {
	case path != "" && hasData:
		return nil, "", errors.New("give either path or data, not both")
	case path != "":
		st, err := os.Stat(path)
		if err != nil {
			return nil, "", err
		}
		if !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > int64(max) {
			return nil, "", fmt.Errorf("%s is %d bytes; want a regular file of 1..%d bytes", path, st.Size(), max)
		}
		b, err := os.ReadFile(path)
		return b, path, err
	case hasData:
		b, err := hexData(a, "data", min(max, maxInline))
		return b, "", err
	}
	return nil, "", errors.New("path or data is required")
}

func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return errors.Join(err, f.Close())
	}
	return f.Close()
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func hex32(v uint32) string { return fmt.Sprintf("0x%08X", v) }

// Invoke implements pluginsdk.Plugin.
func (p *Plugin) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	method := req.GetCapability() + "." + req.GetMethod()
	if !methods[method] {
		return nil, status.Errorf(codes.Unimplemented, "method %s", method)
	}
	args := req.GetArgs().AsMap()
	if args == nil {
		args = map[string]any{}
	}
	d, release, err := p.lease(ctx, req.GetDeviceId(), args)
	if err != nil {
		return nil, err
	}
	defer release()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cl.SetContext(ctx)
	defer d.cl.SetContext(context.Background())

	var res map[string]any
	switch method {
	case "TargetIdentify.identify":
		res, err = d.identify()
	case "FlashProgramming.info":
		res, err = d.flashInfo()
	case "MemoryAccess.read":
		res, err = d.memRead(args)
	case "FlashProgramming.read":
		res, err = d.flashRead(args)
	case "FlashProgramming.verify":
		res, err = d.flashVerify(args)
	case "FlashProgramming.backup":
		res, err = d.flashBackup(args)
	case "FlashProgramming.erase":
		res, err = d.flashErase(args)
	case "FlashProgramming.program":
		res, err = d.flashProgram(ctx, args)
	case "FlashProgramming.restore":
		res, err = d.flashRestore(ctx, args)
	case "FlashProgramming.reset":
		res, err = d.reset(ctx)
	case "FlashProgramming.mac_write":
		res, err = d.macWrite(args)
	}
	if err != nil {
		return nil, wrap(err)
	}
	if d.entry.Sim != nil {
		res["synthetic"] = true
	}
	if st := d.cl.Stats(); st.Retries > 0 {
		res["link_retries"] = float64(st.Retries)
	}
	s, err := structpb.NewStruct(res)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &pluginv1.InvokeResponse{Result: s}, nil
}

func wrap(err error) error {
	var se *jnbl.StatusError
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error())
	case errors.Is(err, jnbl.ErrTimeout):
		return status.Error(codes.Unavailable, err.Error())
	case errors.As(err, &se) && se.Status == jnbl.StatusInvalid:
		return status.Error(codes.OutOfRange, err.Error())
	}
	if _, ok := status.FromError(err); ok && status.Code(err) != codes.Unknown {
		return err
	}
	return status.Error(codes.FailedPrecondition, err.Error())
}

func (d *device) needSupported() error {
	if d.chip.FlashBytes == 0 {
		return status.Errorf(codes.FailedPrecondition, "%s: %s", d.chip.Name, d.chip.ReadOnlyWhy)
	}
	return nil
}

func (d *device) needWritable() error {
	if !d.chip.Writable {
		return status.Errorf(codes.FailedPrecondition, "%s: modification refused: %s", d.chip.Name, d.chip.ReadOnlyWhy)
	}
	return nil
}

func (d *device) chipFields(res map[string]any) {
	c := d.chip
	res["chip"] = c.Name
	res["chip_id"] = hex32(c.ChipID)
	res["bootloader_version"] = hex32(c.Bootloader)
	res["bsl_entry"] = string(d.o.wiring.Entry)
	res["baud"] = float64(d.linkBaud)
	if d.o.wiring.Entry.Wired() {
		res["entry_circuit"] = string(d.o.wiring.Circuit)
		res["lines_atomic"] = d.atomic
	}
	if d.foundAt != romBaud {
		res["resynced_at_baud"] = float64(d.foundAt)
	}
	if d.waited > time.Second {
		res["waited_seconds"] = d.waited.Seconds()
	}
	res["writable"] = c.Writable
	if c.ReadOnlyWhy != "" {
		res["read_only_reason"] = c.ReadOnlyWhy
	}
	if c.FlashBytes == 0 {
		return
	}
	res["flash_bytes"] = float64(c.FlashBytes)
	res["flash_kib"] = float64(c.FlashBytes >> 10)
	res["ram_kib"] = float64(c.RAMBytes >> 10)
	res["eeprom_bytes"] = float64(c.EEPROMBytes)
	res["sector_bytes"] = float64(jnbl.SectorBytes)
	res["firmware_id"] = hex32(c.FirmwareID)
	res["mac"] = jnbl.MACString(c.MAC())
	res["factory_mac"] = jnbl.MACString(c.FactoryMAC)
	if !c.MACReadable {
		res["mac"], res["factory_mac"], res["customer_mac"] = "unreadable", "unreadable", "unreadable"
	} else if c.CustomerMACSet() {
		res["customer_mac"] = jnbl.MACString(c.CustomerMAC)
	} else {
		res["customer_mac"] = "not programmed"
	}
	res["flash_id"] = fmt.Sprintf("%02X %02X", c.FlashMfr, c.FlashDev)
	s := c.Settings
	res["customer_settings"] = map[string]any{"raw": hex32(s.Raw), "code_read_protection": s.CRP.String(), "cpu_jtag": s.CPUJTAG,
		"brownout_mv": float64(s.VBOmV), "index_sector_readable": c.ATEReadable}
}

func (d *device) identify() (map[string]any, error) {
	res := map[string]any{"interface": "NXP JN516x serial bootloader"}
	d.chipFields(res)
	res["note"] = "the chip stays in the bootloader until FlashProgramming.reset"
	return res, nil
}

func (d *device) flashInfo() (map[string]any, error) {
	res, _ := d.identify()
	delete(res, "note")
	if err := d.needSupported(); err != nil {
		return res, nil
	}
	res["sectors"] = float64(d.chip.Sectors())
	ext := map[string]any{"needed": !d.chip.NativeEEPROM(), "path": d.extensionPath()}
	if !d.chip.NativeEEPROM() {
		if b, err := os.ReadFile(d.extensionPath()); err == nil {
			ext["present"], ext["sha256"] = true, shaHex(b)
		} else {
			ext["present"] = false
			ext["note"] = "EEPROM (PDM) backup/erase/restore and mac_write need NXP's " + d.chip.ExtensionName() + " (from the JN51xx Production Flash Programmer, JN-SW-4407) at this path; it is not distributed with hwlab"
		}
	}
	res["eeprom_extension"] = ext
	res["backup_required_for_modification"] = true
	res["protected"] = []any{"index sector (factory/customer MAC, customer settings): never erased; customer MAC only by mac_write, once",
		"EEPROM (PDM): only erase mode=eeprom and restore include_eeprom=true touch it", "flash outside the image: kept by program erase=sectors"}
	res["tokens"] = map[string]any{"program": tokProgram, "restore": tokRestore, "erase_sectors": tokEraseSectors, "erase_chip": tokEraseChip,
		"erase_eeprom": tokEraseEEPROM, "restore_eeprom": "confirm_config=" + tokRestoreEEPROM, "program_erase_chip": "confirm_config=" + tokEraseChip, "mac_write": tokMAC}
	return res, nil
}

type window struct {
	lo, hi uint32
	name   string
}

func (d *device) windows() []window {
	return []window{{jnbl.RAMBase, jnbl.RAMBase + uint32(d.chip.RAMBytes), "RAM"},
		{jnbl.AddrIP2111Config, jnbl.AddrFactoryMAC + 16, "index sector (settings, MACs)"},
		{0x60, 0x68, "bootloader version"}}
}

func (d *device) memRead(a map[string]any) (map[string]any, error) {
	if err := d.needSupported(); err != nil {
		return nil, err
	}
	addr, ok, err := u32Arg(a, "address")
	if err != nil {
		return nil, argErr(err)
	}
	if !ok {
		return nil, argErr(errors.New("address is required"))
	}
	path, _ := a["path"].(string)
	max := maxInline
	if path != "" {
		max = maxMemFile
	}
	nf, ok, err := optNumber(a, "length")
	if err != nil || !ok || nf < 1 || nf > float64(max) || nf != math.Trunc(nf) {
		return nil, argErr(fmt.Errorf("length: want an integer 1..%d", max))
	}
	n := int(nf)
	if uint64(addr)+uint64(n) > math.MaxUint32+1 {
		return nil, argErr(errors.New("address+length wraps"))
	}
	periph, err := optBool(a, "allow_peripheral")
	if err != nil {
		return nil, argErr(err)
	}
	region := ""
	for _, w := range d.windows() {
		if addr >= w.lo && uint64(addr)+uint64(n) <= uint64(w.hi) {
			region = w.name
		}
	}
	if region == "" && !periph {
		return nil, status.Errorf(codes.PermissionDenied, "0x%08X+%d is outside RAM, the index-sector settings/MAC words and the bootloader version: reading peripherals can have side effects, pass allow_peripheral=true", addr, n)
	}
	b, err := d.cl.Read(jnbl.SpaceRAM, addr, n, nil)
	if err != nil {
		return nil, err
	}
	res := map[string]any{"address": hex32(addr), "length": float64(n), "sha256": shaHex(b)}
	if region != "" {
		res["region"] = region
	}
	if path != "" {
		if err := writeNew(path, b); err != nil {
			return nil, err
		}
		res["path"] = path
	} else {
		res["data"] = hex.EncodeToString(b)
	}
	return res, nil
}

// flashRange validates [addr, addr+n) against the flash.
func (d *device) flashRange(addr uint32, n int) error {
	if err := d.needSupported(); err != nil {
		return err
	}
	if n < 1 || uint64(addr)+uint64(n) > uint64(d.chip.FlashBytes) {
		return argErr(fmt.Errorf("0x%08X+%d is outside the %d KiB flash", addr, n, d.chip.FlashBytes>>10))
	}
	return nil
}

func (d *device) needReadable() error {
	if d.chip.Settings.CRP != jnbl.CRPNone {
		return status.Errorf(codes.FailedPrecondition, "%s: code read protection %s: the flash cannot be read over the UART", d.chip.Name, d.chip.Settings.CRP)
	}
	return nil
}

// readTwice reads a range twice and requires identical bytes.
func (d *device) readTwice(s jnbl.Space, addr uint32, n int) ([]byte, error) {
	a, err := d.cl.Read(s, addr, n, nil)
	if err != nil {
		return nil, err
	}
	b, err := d.cl.Read(s, addr, n, nil)
	if err != nil {
		return nil, err
	}
	if sa, sb := shaHex(a), shaHex(b); sa != sb {
		return nil, status.Errorf(codes.DataLoss, "%s 0x%08X+%d: two reads differ (SHA-256 %s, %s): the link is unreliable, lower baud", s, addr, n, sa, sb)
	}
	return a, nil
}

func (d *device) flashRead(a map[string]any) (map[string]any, error) {
	if err := d.needSupported(); err != nil {
		return nil, err
	}
	space, _ := a["space"].(string)
	if space == "" {
		space = "flash"
	}
	if space != "flash" && space != "eeprom" {
		return nil, argErr(fmt.Errorf("space %q: want flash or eeprom", space))
	}
	size := d.chip.FlashBytes
	if space == "eeprom" {
		size = d.chip.EEPROMBytes
	} else if err := d.needReadable(); err != nil {
		return nil, err
	}
	addr, _, err := u32Arg(a, "address")
	if err != nil {
		return nil, argErr(err)
	}
	if int(addr) >= size {
		return nil, argErr(fmt.Errorf("address 0x%X is outside the %d-byte %s", addr, size, space))
	}
	n := size - int(addr)
	if nf, ok, err := optNumber(a, "length"); err != nil {
		return nil, argErr(err)
	} else if ok {
		if nf < 1 || nf != math.Trunc(nf) || int(addr)+int(nf) > size {
			return nil, argErr(fmt.Errorf("length %v: want an integer 1..%d", nf, size-int(addr)))
		}
		n = int(nf)
	}
	path, _ := a["path"].(string)
	if path == "" && n > maxInline {
		return nil, argErr(fmt.Errorf("length %d: at most %d bytes inline; pass path to read more", n, maxInline))
	}
	t0 := time.Now()
	var b []byte
	if space == "eeprom" {
		err = d.withEEPROM(func() error {
			b, err = d.readTwice(jnbl.SpaceEEPROM, addr, n)
			return err
		})
	} else {
		b, err = d.readTwice(jnbl.SpaceFlash, addr, n)
	}
	if err != nil {
		return nil, err
	}
	res := map[string]any{"space": space, "address": hex32(addr), "length": float64(n), "sha256": shaHex(b), "double_read_verified": true, "read_seconds": time.Since(t0).Seconds()}
	if path != "" {
		if err := writeNew(path, b); err != nil {
			return nil, err
		}
		res["path"] = path
		return res, nil
	}
	res["data"] = hex.EncodeToString(b)
	return res, nil
}

// loadImage reads path/data and returns the bytes to place at addr.
func (d *device) loadImage(a map[string]any) (*jnbl.Image, uint32, string, error) {
	addr, hasAddr, err := u32Arg(a, "address")
	if err != nil {
		return nil, 0, "", argErr(err)
	}
	format, _ := a["format"].(string)
	if format != "" && format != "auto" && format != "raw" {
		return nil, 0, "", argErr(fmt.Errorf("format %q: want auto or raw", format))
	}
	b, path, err := readFile(a, max(d.chip.FlashBytes+4, 1))
	if err != nil {
		return nil, 0, "", argErr(err)
	}
	im, err := jnbl.ParseImage(b, format == "raw")
	if err != nil {
		return nil, 0, "", argErr(err)
	}
	if format == "raw" && im.Prefixed {
		im = &jnbl.Image{Data: b, Raw: true}
	}
	if im.Prefixed {
		if im.FirmwareID != d.chip.FirmwareID {
			return nil, 0, "", status.Errorf(codes.FailedPrecondition, "image firmware id %s is for another part than this %s (%s): build the image for this chip", hex32(im.FirmwareID), d.chip.Name, hex32(d.chip.FirmwareID))
		}
		if hasAddr && addr != 0 {
			return nil, 0, "", argErr(errors.New("an NXP .bin image starts at address 0"))
		}
		addr = 0
	}
	if err := d.flashRange(addr, len(im.Data)); err != nil {
		return nil, 0, "", err
	}
	return im, addr, path, nil
}

func (d *device) flashVerify(a map[string]any) (map[string]any, error) {
	if err := d.needSupported(); err != nil {
		return nil, err
	}
	if err := d.needReadable(); err != nil {
		return nil, err
	}
	im, addr, path, err := d.loadImage(a)
	if err != nil {
		return nil, err
	}
	got, err := d.cl.Read(jnbl.SpaceFlash, addr, len(im.Data), nil)
	if err != nil {
		return nil, err
	}
	diff, first := 0, -1
	for i := range got {
		if got[i] != im.Data[i] {
			diff++
			if first < 0 {
				first = i
			}
		}
	}
	res := map[string]any{"address": hex32(addr), "length": float64(len(im.Data)), "match": diff == 0, "image_sha256": shaHex(im.Data),
		"flash_sha256": shaHex(got), "method": "read back", "prefixed_image": im.Prefixed}
	if diff > 0 {
		res["differing_bytes"], res["first_difference"] = float64(diff), hex32(addr+uint32(first))
	}
	if path != "" {
		res["path"] = path
	}
	return res, nil
}

// reset releases the program pin and restarts the chip into its flash image.
func (d *device) reset(ctx context.Context) (map[string]any, error) {
	w := d.o.wiring
	if err := w.Release(d.conn.Lines); err != nil {
		return nil, err
	}
	res := map[string]any{"reset": true}
	if err := d.cl.Reset(); err != nil {
		if !w.Entry.Wired() {
			return nil, fmt.Errorf("RESET request: %w (reset the board by hand with MISO released)", err)
		}
		if lerr := w.ResetToApp(ctx, d.conn.Lines); lerr != nil {
			return nil, errors.Join(err, lerr)
		}
		res["via"] = "RESET_N pulse (the RESET request was not answered)"
	} else {
		res["via"] = "RESET request"
	}
	d.left = true
	note := "the chip restarted from flash; with a valid image and SPI MISO released the application runs"
	if !w.Entry.Wired() {
		note += " (release MISO if you still hold it)"
	}
	res["note"] = note
	return res, nil
}

// parseMAC reads an 8-byte EUI-64 in hex with optional separators.
func parseMAC(s string) ([8]byte, error) {
	var m [8]byte
	h := strings.NewReplacer(":", "", "-", "", " ", "", ".", "").Replace(strings.TrimPrefix(strings.TrimSpace(s), "0x"))
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 8 {
		return m, fmt.Errorf("mac %q: want 8 bytes (EUI-64), e.g. 00:15:8D:00:12:34:56:78", s)
	}
	copy(m[:], b)
	if jnbl.Blank(m[:]) || binary.BigEndian.Uint64(m[:]) == 0 {
		return m, fmt.Errorf("mac %s is not a usable address", jnbl.MACString(m))
	}
	return m, nil
}

func (d *device) macWrite(a map[string]any) (map[string]any, error) {
	if err := d.needSupported(); err != nil {
		return nil, err
	}
	if err := d.needWritable(); err != nil {
		return nil, err
	}
	s, _ := a["mac"].(string)
	mac, err := parseMAC(s)
	if err != nil {
		return nil, argErr(err)
	}
	dry, err := optBool(a, "dry_run")
	if err != nil {
		return nil, argErr(err)
	}
	cur, err := d.cl.Read(jnbl.SpaceRAM, jnbl.AddrCustomerMAC, 16, nil)
	if err != nil {
		return nil, fmt.Errorf("read the customer MAC word: %w", err)
	}
	var word [16]byte
	copy(word[:], mac[:])
	copy(word[8:], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	res := map[string]any{"mac": jnbl.MACString(mac), "factory_mac": jnbl.MACString(d.chip.FactoryMAC), "page": float64(jnbl.CustomerMACPage),
		"word": float64(jnbl.CustomerMACWord), "word_address": hex32(jnbl.AddrCustomerMAC), "request_hex": hex.EncodeToString(append([]byte{jnbl.CustomerMACPage, jnbl.CustomerMACWord}, word[:]...)),
		"warning": "the customer MAC word is one-time programmable: it can never be changed or erased again; the factory MAC stays readable"}
	if !jnbl.Blank(cur) {
		return nil, status.Errorf(codes.FailedPrecondition, "the customer MAC word is already programmed (%s): it is one-time programmable and cannot be written again", hex.EncodeToString(cur))
	}
	if dry {
		res["dry_run"] = true
		res["would_need"] = "confirm=" + tokMAC + " and " + map[bool]string{true: "nothing else (the bootloader programs the index sector itself)", false: "NXP's " + d.chip.ExtensionName() + " in " + ExtensionDir()}[d.chip.NativeIndexSector()]
		return res, nil
	}
	if err := tokenIs(a, "confirm", tokMAC, "programming the one-time programmable customer MAC"); err != nil {
		return nil, err
	}
	write := func() error { return d.cl.IndexSectorWrite(jnbl.CustomerMACPage, jnbl.CustomerMACWord, word) }
	if d.chip.NativeIndexSector() {
		err = write()
	} else {
		err = d.withExtension(write)
	}
	if err != nil {
		return nil, fmt.Errorf("program the customer MAC: %w", err)
	}
	got, err := d.cl.Read(jnbl.SpaceRAM, jnbl.AddrCustomerMAC, 8, nil)
	if err != nil {
		return nil, fmt.Errorf("programmed; read back: %w", err)
	}
	copy(d.chip.CustomerMAC[:], got)
	if !d.chip.CustomerMACSet() || d.chip.CustomerMAC != mac {
		return nil, status.Errorf(codes.DataLoss, "the customer MAC word reads %s after programming %s", hex.EncodeToString(got), jnbl.MACString(mac))
	}
	res["programmed"], res["verified"] = true, true
	return res, nil
}
