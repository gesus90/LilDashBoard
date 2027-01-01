# Optional RAM timing readers

Linux does not report RAM timings. This helper reads them as root and passes only numbers to the dashboard. It has two services, install the one you need:

| | `lildashboard-timings` | `lildashboard-spd` |
|---|---|---|
| Shows | **Active** timings, straight from the memory controller | JEDEC **profile** of each module, not the active timings |
| Needs | One of the Intel CPUs below | DDR4 or DDR5 modules and a kernel driver |
| Rights | `/dev/mem`, read-only | No capabilities, no devices |

If both are installed, the active timings win. Without them, or if anything is unclear, the dashboard shows `—`.

## Security of the active timings

The timings sit in registers of the CPU that Linux only offers through `/dev/mem`. Know what that means before you install it:

- The service runs as root with `CAP_SYS_RAWIO` and `CAP_SYS_ADMIN`. Without its sandbox, a program with these rights controls the whole machine. Only install a binary you built yourself, and keep it writable for root only.
- Of all hardware, the systemd sandbox lets the service open only `/dev/mem`, and only for reading. It has no network, takes no input and ends after three seconds.
- The helper checks the CPU first and then reads a fixed list of registers. It never writes to memory, PCI, MSR, SPD or I2C and never loads a driver.
- Kernel lockdown, usually on with Secure Boot, blocks `/dev/mem`. Then the timings stay `—`. Do not switch off Secure Boot for this.

The web server never touches `/dev/mem`. It reads `/run/lildashboard-timings/active.json`, which holds type, data rate, four timings and the number of channels.

## Supported CPUs for active timings

| CPU | Memory | Registers from Intel's datasheets | Checked on |
|---|---|---|---|
| Core 8th and 9th generation, Xeon E (Coffee Lake) | DDR4 | [337345](https://cdrdv2.intel.com/v1/dl/getContent/337345) | Core i7-9700T |
| Core 13th and 14th generation, Core 200H (Raptor Lake) | DDR4, DDR5, LPDDR4x, LPDDR5 | [743846](https://cdrdv2.intel.com/v1/dl/getContent/743846), [764981](https://edc.intel.com/content/www/us/en/design/publications/13th-generation-core-processor-datasheet-volume-2-of-2/), IDs in [743844](https://cdrdv2.intel.com/v1/dl/getContent/743844) | Core 5 220H with LPDDR5 |

The field layout was compared with [Memtest86+](https://github.com/memtest86plus/memtest86plus/tree/main/system/imc/x86). Other CPUs are refused.

- The dashboard only shows active timings if type and clock match what the BIOS reports for the modules. Channels with different timings are listed separately.
- Coffee Lake has a single value for tRCD and tRP.
- LPDDR5 timings count WCK cycles, as the controller does. Divide by four for the usual CK cycles at full speed.
- Many laptops and mini PCs lower the memory clock when idle. The helper measures for three seconds and keeps the timings of the highest clock.

## Requirements for the profile

A kernel driver that offers the SPD as a read-only file: `ee1004` for DDR4, `spd5118` for DDR5 (Linux 6.11 or newer). Check with:

```sh
ls /sys/bus/i2c/drivers/{ee1004,spd5118}/*/eeprom
```

Every module must be listed. If not, the helper cannot work on this machine. Do not bind drivers or write to the bus by hand, a wrong write can damage a module.

- The helper reads only the first 128 bytes of each module. It never writes to the SPD or the I2C bus. To serve a read, the kernel driver sends the address over the bus. It may also set the page register of the chip if another program left a different page selected. The stored data never changes.
- DDR4 data must match its checksum. The DDR5 checksum covers all pages, so DDR5 values are checked for plausibility instead. XMP and EXPO profiles are not read.
- If one module cannot be read, the helper writes nothing. The dashboard also ignores the file if it does not match the type and number of installed modules.

Decoding follows JEDEC 21-C Annex L (DDR4) and JESD400-5 (DDR5), compared with [decode-dimms](https://git.kernel.org/pub/scm/utils/i2c-tools/i2c-tools.git/tree/eeprom/decode-dimms), [Memtest86+](https://github.com/memtest86plus/memtest86plus/blob/main/system/spd.c) and [illumos](https://github.com/illumos/illumos-gate/blob/master/usr/src/lib/libjedec/common/spd_ddr5.h).

## Install

Build from the repository root and review the service before installing. Use `lildashboard-spd` instead of `lildashboard-timings` in the last three commands for the profile.

```sh
go build -o lildashboard-spd ./contrib/spd
sudo install -D -o root -g root -m 755 lildashboard-spd /usr/local/libexec/lildashboard-spd
sudo install -o root -g root -m 644 contrib/spd/lildashboard-timings.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now lildashboard-timings.service
```

Then restart LilDashBoard, it looks for the files only during its first five minutes. The service runs once per boot. If it fails, `systemctl status lildashboard-timings.service` names the reason.

## Uninstall

```sh
sudo systemctl disable --now lildashboard-timings.service   # and lildashboard-spd.service, if installed
sudo rm -f /etc/systemd/system/lildashboard-timings.service /etc/systemd/system/lildashboard-spd.service
sudo rm -f /usr/local/libexec/lildashboard-spd
sudo rm -rf /run/lildashboard-timings /run/lildashboard-spd
sudo systemctl daemon-reload
```
