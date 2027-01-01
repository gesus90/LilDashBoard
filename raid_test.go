package main

import (
	"os"
	"testing"
)

func TestMDStat(t *testing.T) {
	root := t.TempDir()
	driveFixture(t, root, map[string]string{"/proc/mdstat": readString("testdata/mdstat")})
	list := readArrays(root, nil)
	if len(list) != 4 {
		t.Fatal(list)
	}
	a, b, c, d := list[0], list[1], list[2], list[3]
	if a.Level != "raid5" || a.Alert != "degraded" || a.Expected != 4 || *a.Active != 3 || a.Missing != 1 || a.Members[2].Disk != "sdf" {
		t.Error(a)
	}
	if b.Action != "recover" || *b.Progress != 22.4 || b.Missing != 0 || b.Members[0].Disk != "nvme0n1" ||
		b.Members[2].Role != "spare" || b.Members[3].Role != "faulty" || b.Members[3].Disk != "sdp" {
		t.Error(b)
	}
	if c.State != "readonly" || c.Action != "check" || *c.Progress != 0 || c.Alert != "" || *c.Active != 4 || c.Members[0].Disk != "sdb" {
		t.Error(c)
	}
	if d.Alert != "inactive" || d.Active != nil || d.Members[0].Role != "spare" {
		t.Error(d)
	}
}

func TestMDSysfs(t *testing.T) {
	root := t.TempDir()
	const md = "/sys/block/md0/md/"
	const sys = "/sys/block/md9/md/"
	driveFixture(t, root, map[string]string{
		"/proc/mdstat":     "md0 : active raid5 sda1[0] sdb1[1] sdc1[2](S)\n  40000 blocks [3/3] [UUU]\n  resync = 15.1%\n",
		md + "array_state": "clean\n", md + "level": "raid5", md + "raid_disks": "4", md + "degraded": "1",
		md + "sync_action": "recover", md + "sync_completed": "  40 / 160\n",
		md + "dev-sda1/state": "in_sync,writemostly", md + "dev-sdb1/state": "in_sync",
		md + "dev-sdc1/state": "spare", md + "dev-sdc1/slot": "2",
		md + "dev-sdd1/state": "in_sync", md + "dev-sde1/state": "spare", md + "dev-sde1/slot": "none",
		sys + "array_state": "active", sys + "level": "6", sys + "raid_disks": "5", sys + "degraded": "2",
		sys + "dev-sda2/state": "in_sync", sys + "dev-sdb2/state": "in_sync", sys + "dev-sdc2/state": "in_sync",
		sys + "dev-sdd2/state": "faulty,blocked", sys + "dev-sdf2/state": "spare",
		sys + "sync_action": "check", sys + "sync_completed": "7 / 0",
		"/sys/block/dm-3/slaves/md9p1": "", "/sys/dev/block/dummy": "",
	})
	if err := os.Symlink("../../devices/virtual/block/md0", root+"/sys/dev/block/9:0"); err != nil {
		t.Fatal(err)
	}
	fs := []filesystem{
		{dev: "9:0", device: "array-alias", Mount: "/mnt/Media", Used: 9800, Total: 15000},
		{dev: "253:3", device: "dm-3", Mount: "/mnt/Backup", Used: 1200, Total: 2000},
		{dev: "8:1", device: "sda1", Mount: "/"},
	}
	list := readArrays(root, fs)
	if len(list) != 2 {
		t.Fatal(list)
	}
	a, b := list[0], list[1]
	if a.State != "clean" || a.Alert != "degraded" || a.Action != "recover" || *a.Progress != 25 || a.Missing != 0 ||
		a.Expected != 4 || *a.Active != 3 || len(a.Members) != 5 || a.Members[2].Role != "replacement" || a.Members[4].Role != "spare" ||
		len(a.Mounts) != 1 || a.Mounts[0].Mount != "/mnt/Media" || a.Mounts[0].Used != 9800 {
		t.Error(a)
	}
	if b.Level != "raid6" || *b.Active != 3 || b.Missing != 1 || b.Members[3].Role != "faulty" || b.Progress != nil || len(b.Mounts) != 1 || b.Mounts[0].Mount != "/mnt/Backup" {
		t.Error(b)
	}
	driveFixture(t, root, map[string]string{md + "sync_action": "idle", md + "degraded": "0"})
	a = readArrays(root, fs)[0]
	if a.Action != "" || a.Alert != "" || *a.Active != 4 || a.Progress != nil {
		t.Fatal("stale mdstat overrides sysfs", a)
	}
}

func TestMDIncomplete(t *testing.T) {
	root := t.TempDir()
	if len(readArrays(root, nil)) != 0 {
		t.Fatal("phantom arrays")
	}
	driveFixture(t, root, map[string]string{
		"/proc/mdstat":                     "md5 : active raid1 sda[0] sdb[1]\n 100 blocks [UU]\n resync = PENDING\nmd6 : active raid0 mmcblk1p10[0] vda2[1]\n",
		"/sys/block/md5/md/sync_completed": "99 / 50",
		"/sys/block/md8/md/array_state":    "clear",
		"/sys/block/mdfoo/md/level":        "invalid",
	})
	list := readArrays(root, nil)
	if len(list) != 2 || list[0].Alert != "resync" || list[0].Progress != nil || *list[0].Active != 2 || *list[1].Active != 2 ||
		list[1].Members[0].Disk != "mmcblk1" || list[1].Members[1].Disk != "vda" {
		t.Fatal(list)
	}
}
