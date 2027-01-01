# Optional SPD reader for RAM timings

Linux does not report RAM timings. This helper reads the JEDEC profile that each DDR4 or DDR5 module stores about itself (SPD) and passes it to the dashboard. **These are profile values, not the active timings.** The BIOS may use others, for example with XMP or EXPO. XMP and EXPO profiles are not read.

Without the helper, or if anything is unclear, the dashboard shows `—`. LPDDR and older memory are not supported.

## Requirements

Linux with systemd and a kernel driver that offers the SPD as a read-only file: `ee1004` for DDR4, `spd5118` for DDR5 (Linux 6.11 or newer). Check with:

```sh
ls /sys/bus/i2c/drivers/{ee1004,spd5118}/*/eeprom
```

If nothing is listed, the helper cannot work on this machine. Do not bind drivers or write to the bus by hand, a wrong write can damage a module.

## Install

Build from the repository root and review the service before installing.

```sh
go build -o lildashboard-spd ./contrib/spd
sudo install -D -m 755 lildashboard-spd /usr/local/libexec/lildashboard-spd
sudo install -m 644 contrib/spd/lildashboard-spd.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now lildashboard-spd.service
```

Then restart LilDashBoard. It looks for the file only during its first five minutes.

## What it does

- It runs once per boot as root, without capabilities, network or access to `/dev/i2c-*`. `/sys` is mounted read-only for it.
- It reads only the first 128 bytes of each module. The helper never writes to the SPD or the I2C bus. To serve a read, the kernel driver sends the address over the bus. It may also set the page register of the chip if another program left a different page selected. The stored data never changes.
- DDR4 data must match its checksum. The DDR5 checksum covers all pages, so DDR5 values are checked for plausibility instead.
- Only memory type, data rate, four timings and the number of modules go into `/run/lildashboard-spd/profiles.json`. Serial and part numbers are never read.
- If one module cannot be read, the helper writes nothing. The dashboard also ignores the file if it does not match the type and number of installed modules.

To remove it, run `sudo systemctl disable --now lildashboard-spd.service`. The file disappears on reboot.

Decoding follows JEDEC 21-C Annex L (DDR4) and JESD400-5 (DDR5), compared with [decode-dimms](https://git.kernel.org/pub/scm/utils/i2c-tools/i2c-tools.git/tree/eeprom/decode-dimms), [Memtest86+](https://github.com/memtest86plus/memtest86plus/blob/main/system/spd.c) and [illumos](https://github.com/illumos/illumos-gate/blob/master/usr/src/lib/libjedec/common/spd_ddr5.h).
