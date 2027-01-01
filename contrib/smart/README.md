# Optional SMART timer

The web server stays unprivileged. A separate systemd service reads SMART health and attributes every 30 minutes. It takes no requests, has no network access and runs no self-tests. The only output is a small JSON file per disk under `/run/lildashboard-smart/` with numbers, flags and timestamps. The kernel disk sequence prevents reuse after a drive swap.

## Install on Ubuntu 24.04

Use the distribution's smartmontools 7.4 or newer and a kernel with `/sys/block/*/diskseq`. If needed, install the package with `sudo apt install smartmontools`. Its separate smartd service has its own polling policy. Check that policy before relying on standby.

1. Choose whole disks. For example, inspect `readlink -f /sys/block/sda` and `cat /sys/block/sda/device/vendor`. The timer accepts local NVMe namespaces, direct SATA and SATA behind a SAS HBA with an `end_device-…` path and vendor `ATA`. Only include disks with reliable SAT pass-through and power-mode reporting. Omit USB bridges, native SAS disks and hardware RAID volumes.
2. Edit the fixed `devices` list in [main.go](main.go) and the matching read-only `DeviceAllow` lines in [the service](lildashboard-smart.service). For example, use `"sda",` and `DeviceAllow=/dev/sda r`. Remove the NVMe example if unused. Recheck names after hardware changes.
3. Build from the repository root and install the reviewed files.

```sh
go build -o lildashboard-smart ./contrib/smart
sudo install -D -o root -g root -m 755 lildashboard-smart /usr/local/libexec/lildashboard-smart
sudo install -o root -g root -m 644 contrib/smart/lildashboard-smart.service contrib/smart/lildashboard-smart.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now lildashboard-smart.timer
sudo systemctl start lildashboard-smart.service
systemctl list-timers lildashboard-smart.timer
cat /run/lildashboard-smart/sda.json
```

Replace `sda` in the last command with a configured disk. An awake SATA disk with SMART support should report `passed` and, where available, `reallocated`, `pending` and `uncorrectable` (ATA attributes 5, 197 and 198). Allow up to a minute for the dashboard cache to refresh.

For SATA the helper runs `/usr/sbin/smartctl -j -q noserial -H -A -d sat -n standby,3,5` with the fixed device path. The [power check](https://github.com/smartmontools/smartmontools/blob/RELEASE_7_4/smartmontools/smartctl.8.in#L883-L929) stops the read during sleep or standby (exit 3) or when the power mode is unknown (exit 5). There is no retry with auto-detection. Standby keeps the last reading and its original timestamp. A first observation in standby has no measurements. If a read fails, check `systemctl status lildashboard-smart.service` and the configured names and permissions. Never remove the power check to force a result.

## Uninstall

```sh
sudo systemctl disable --now lildashboard-smart.timer
sudo systemctl stop lildashboard-smart.service
sudo rm -f /etc/systemd/system/lildashboard-smart.service /etc/systemd/system/lildashboard-smart.timer
sudo rm -f /usr/local/libexec/lildashboard-smart
sudo systemctl daemon-reload
sudo rm -f /run/lildashboard-smart/*.json
if [ -d /run/lildashboard-smart ]; then sudo rmdir /run/lildashboard-smart; fi
```

The runtime directory also disappears on reboot. The dashboard continues to use matching smartd logs.
