# esprom: ESP32-S31 over its USB-Serial/JTAG

Board: ESP32-S31-Function-CoreBoard-1 (ESP32-S31-WROOM-3 module), chip
ESP32-S31NRV16 revision v0.0, ROM `esp32s31-20251218`, on its USB-Serial/JTAG
Type-C port (`303a:1001`), macOS host. The board ran an ESP-IDF v6.1.1
application in `ota_0`. Before this change `identify` failed with "unknown
chip id 32".

## Parameters

* Chip id 32 from GET_SECURITY_INFO (no ROM magic word: the word read at
  0x40001000 is 0); image chip id `0x0020` (ESP-IDF v6.1.1
  `esp_app_format.h` `ESP_CHIP_ID_ESP32S31`).
* ESP-IDF v6.1.1 `soc/esp32s31` `reg_base.h`: SPI1 (`DR_REG_FLASH_SPI1_BASE`)
  0x20501000 with the SPI_MEM user-command layout (W0 at +0x58); eFuse
  (`DR_REG_EFUSE_BASE`) 0x20715000; `efuse_reg.h`: RD_WR_DIS +0x2C,
  RD_REPEAT_DATA0..4 +0x30.., RD_MAC_SYS0..5 at **+0x50** (not +0x44 as on
  S3/C6/H2/C5).
* `esp32s31` eFuse table: MAC BLK1 0..47, MAC_EXT 48..63, wafer minor
  114/4, major 118/2, PSRAM_CAP 127/3, TEMP 130/2, PSRAM_VENDOR 132/2,
  PKG_VERSION 134/2; BLK0 SPI_BOOT_CRYPT_CNT 85/3, SECURE_BOOT_EN 130,
  DIS_DOWNLOAD_MODE 144 (used when GET_SECURITY_INFO is unavailable).
* Bootloader at 0x2000; stub: esp-flasher-stub v2.0.0 `esp32s31.json`
  (Apache-2.0 OR MIT, release asset, SHA-256 `8d6ba305…`, the same file
  esptool 5.7.0 ships as its default stub). It loads at 0x2F001000 (HP SRAM)
  and has no optional plugins.
* The USB-Serial/JTAG reset and download sequences are the ones the plugin
  uses for the other USJ chips; they worked unchanged.
* JTAG (espusbjtag): two TAPs, LP core `0x00003c25` at index 0 and HP core
  `0x00020c25` at index 1 (OpenOCD-esp32 `target/esp32s31.cfg`); reported
  as a chip hint only.

## Run

| Step | Result |
|---|---|
| identify | 1.4 s, one SYNC; ESP32-S31, ESP32-S31NRV16, v0.0, 16 MB PSRAM, MAC equal to the USB serial number, EUI-64 from MAC_EXT, no flash encryption, no secure boot; flash JEDEC `46 40 18`, 16 MiB |
| flash info | partition table (nvs, otadata, scratch, ota_0, ota_1, zbnv, coredump, hubdata), app descriptor of ota_0 (IDF v6.1.1, image chip id 0x0020), otadata, bootloader at 0x2000 |
| read 4 KiB at 0x2000 | the bootloader image header (0xE9, chip id 0x0020) |
| backup | 16 MiB read twice in 149 s, identical, chip SPI_FLASH_MD5 equal; stored in `artifacts/esprom-flash` |
| program (scratch, raw, 3 sectors) | 0.19 s, MD5 verified; READ_FLASH read-back and SPI_FLASH_MD5 verify equal to the pattern |
| erase (refused) | the backup gate refused a region erase after the program: the bytes no longer matched the backup |
| restore `partition=scratch` | 3 sectors rewritten, `matches_backup` |
| erase region 0x13000 (one sector) | `blank_verified`, read back as 0xFF |
| restore `partition=scratch` | 1 sector rewritten, `matches_backup` |
| verify whole flash against the backup | chip MD5 equal |
| reset mode=run (console 4 s) | ROM `SPI_FAST_FLASH_BOOT`, the 2nd stage bootloader listed the partition table and loaded ota_0 |
| espusbjtag jtag identify | two TAPs as above, ESP32-S31 chip hint |

The scratch partition is a data partition, so every write there needed
`confirm_protected=modify-protected-region`; the application slots were not
written.

## Not run

App and chip erase, an ESP image program, restore by address+length,
`mode=bootloader` on its own, the FLASH_DATA block restart.
