package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFilesystemsSkipFileMounts(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "hosts")
	volume := filepath.Join(dir, "volume")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(volume, 0700); err != nil {
		t.Fatal(err)
	}

	// Der kürzere Dateipfad darf das eingehängte Verzeichnis nicht verdrängen.
	info := fmt.Sprintf("1 0 8:1 /hosts %s rw - ext4 /dev/sda1 rw\n"+
		"2 0 8:1 / %s rw - ext4 /dev/sda1 rw\n", file, volume)
	if got := filesystemsFromMountInfo(info); len(got) != 1 || got[0].Mount != volume {
		t.Fatalf("got %+v, want only %s", got, volume)
	}
}

// Units aus älteren Versionen starten noch mit -firmware.
func TestOldFirmwareFlagIgnored(t *testing.T) {
	args, set := os.Args, flag.CommandLine
	defer func() { os.Args, flag.CommandLine = args, set }()
	for _, old := range [][]string{{"-firmware", "lvfs"}, {"-firmware=off"}, {"--firmware", "other"}} {
		flag.CommandLine = flag.NewFlagSet("lildashboard", flag.PanicOnError)
		os.Args = append(append([]string{"lildashboard"}, old...), "-version")
		if err := run(); err != nil {
			t.Error(old, err)
		}
	}
}
