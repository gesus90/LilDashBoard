# Optional SMART timer

Use this only if the dashboard cannot read enough data from smartd. Keep the web server unprivileged. The separate system service runs as root, has no network access and takes no requests. It needs Linux with `/sys/block/*/diskseq`, systemd and smartmontools 7.5 at `/usr/sbin/smartctl`.

1. Edit the fixed device list in [main.go](main.go) before building. Use kernel names of directly attached NVMe namespaces or plain SATA disks. Check the names again after hardware changes. Leave out USB bridges, RAID controllers and any disk whose standby detection you cannot rely on.
2. Build from the repository root and review the service and timer before installing.

```sh
go build -o lildashboard-smart ./contrib/smart
sudo install -D -m 755 lildashboard-smart /usr/local/libexec/lildashboard-smart
sudo install -m 644 contrib/smart/lildashboard-smart.service contrib/smart/lildashboard-smart.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now lildashboard-smart.timer
```

The timer runs every 30 minutes. For SATA it specifies the device type and uses [`-n standby,3,5`](https://github.com/smartmontools/smartmontools/blob/RELEASE_7_5/smartmontools/smartctl.8.in#L900-L940) to skip sleeping disks and stop if the power mode is unknown. The last successful sample remains visible with its age if a later read fails.

Only numeric readings, flags, the timestamp and the kernel disk sequence number go into locally readable JSON under `/run/lildashboard-smart/`. A disk replacement invalidates the sample. The dashboard uses the newer of this file and the matching smartd log. To stop collection, run `sudo systemctl disable --now lildashboard-smart.timer`. The files disappear on reboot.
