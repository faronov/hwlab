package target

import "github.com/faronov/hwlab/plugins/telink/sws"

// tlsr825x covers the TLSR825x family (chip id 0x5562 on SWire): TLSR8250,
// 8251, 8253, 8258 and relatives. The chip id does not tell them apart.
var tb04Regions = []sws.Region{
	{Name: "application", Start: 0x00000, End: 0x70000, Class: sws.ClassApp},
	{Name: "aps-journal", Start: 0x70000, End: 0x72000, Class: sws.ClassJournal},
	{Name: "child-journal", Start: 0x72000, End: 0x74000, Class: sws.ClassJournal},
	{Name: "security-journal", Start: 0x74000, End: 0x76000, Class: sws.ClassJournal},
	{Name: "factory-eui64", Start: 0x76000, End: 0x77000, Class: sws.ClassFactory},
	{Name: "factory-config-adc", Start: 0x77000, End: 0x78000, Class: sws.ClassFactory},
}

// tuyaPlugRegions is the map of a TS011F plug (Tuya ZTU module, 1 MiB flash)
// with its stock firmware. 0xD8000-0x100000 cannot be regenerated, except for
// the bootloader's update marker.
var tuyaPlugRegions = []sws.Region{
	{Name: "bootloader", Start: 0x00000, End: 0x08000, Class: sws.ClassApp},
	{Name: "application", Start: 0x08000, End: 0x70000, Class: sws.ClassApp},
	{Name: "ota-staging", Start: 0x70000, End: 0xD8000, Class: sws.ClassApp},
	{Name: "stock-nv", Start: 0xD8000, End: 0xF7000, Class: sws.ClassFactory},
	{Name: "ota-marker", Start: 0xF7000, End: 0xF8000, Class: sws.ClassJournal},
	{Name: "pin-config", Start: 0xF8000, End: 0xF9000, Class: sws.ClassFactory},
	{Name: "device-records", Start: 0xF9000, End: 0xFE000, Class: sws.ClassFactory},
	{Name: "chip-calibration", Start: 0xFE000, End: 0xFF000, Class: sws.ClassFactory},
	{Name: "factory-eui64", Start: 0xFF000, End: 0x100000, Class: sws.ClassFactory},
}

// scratchLayout opens the whole flash of a sacrificial board, for example to
// rehearse another vendor's bootloader, which needs its own flash map.
func scratchLayout(name string, size uint32) layoutDef {
	return layoutDef{
		Layout:  sws.Layout{Name: name, Size: size, Regions: []sws.Region{{Name: "scratch", Start: 0, End: size, Class: sws.ClassApp}}},
		Source:  "a board given up by its owner",
		Scratch: true,
	}
}

var tlsr825x = &Family{
	Name:        "TLSR825x",
	ChipIDs:     []uint16{0x5562},
	SRAMStart:   0x840000,
	SRAMEnd:     0x850000,
	VariantNote: "chip id 0x5562 is shared by all TLSR825x; the variant is not determined",
	layouts: []layoutDef{{
		Layout:   sws.Layout{Name: "tb04-512k", Size: 0x80000, Regions: tb04Regions},
		Source:   "zigbee-rs docs/book/src/platform-guides/telink.md, TB-04 module",
		Evidence: []string{"factory-eui64"},
	}, {
		// Same map for boards whose factory sectors were never programmed;
		// zigbee-rs then derives the EUI-64 from the flash unique id.
		Layout:       sws.Layout{Name: "tb04-512k-nofactory", Size: 0x80000, Regions: tb04Regions},
		Source:       "zigbee-rs TB-04 map, factory block blank (tlsr8258-hal flash.rs EUI fallback)",
		BlankFactory: true,
	}, {
		Layout: sws.Layout{
			Name: "ts011f-tuya-1m", Size: 0x100000, Regions: tuyaPlugRegions,
			ReadOnly: "the map comes from static analysis of public firmware and has not been compared with a dump of a real board",
		},
		Source:   "static analysis of the stock TS011F firmware",
		Evidence: []string{"pin-config", "factory-eui64"},
	},
		scratchLayout("scratch-512k", 0x80000),
		scratchLayout("scratch-1m", 0x100000),
	},
}
