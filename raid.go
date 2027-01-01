package main

import (
	"cmp"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// RAID-Rollen gehören der Partition im jeweiligen Array. Eine Platte kann
// gleichzeitig in mehreren Arrays und in verschiedenen Rollen vorkommen.
type raidMember struct {
	Device string `json:"device"`
	Disk   string `json:"disk"`
	Role   string `json:"role"`
}

type raidArray struct {
	Name     string       `json:"name"`
	Level    string       `json:"level"`
	State    string       `json:"state"`
	Expected int          `json:"expected"`
	Active   *int         `json:"active"`
	Degraded int          `json:"degraded"`
	Missing  int          `json:"missing"`
	Members  []raidMember `json:"members"`
	Action   string       `json:"action,omitempty"`
	Progress *float64     `json:"progress,omitempty"`
	Alert    string       `json:"alert,omitempty"`
	Mounts   []filesystem `json:"mounts,omitempty"`
}

var (
	mdName        = regexp.MustCompile(`^md(_d)?[0-9]+$`)
	mdDevice      = regexp.MustCompile(`^([[:alnum:]_-]+)\[[0-9]+\]((\([A-Z]\))*)$`)
	mdCounts      = regexp.MustCompile(`\[([0-9]+)/([0-9]+)\]`)
	mdSlots       = regexp.MustCompile(`\[([U_]+)\]`)
	mdSync        = regexp.MustCompile(`\b(recovery|recover|resync|check|repair|reshape)\s*=\s*(([0-9]+(\.[0-9]+)?)%)?`)
	partitionName = regexp.MustCompile(`^((?:[shv]d|xvd)[a-z]+|(?:nvme[0-9]+n[0-9]+|mmcblk[0-9]+|md(?:_d)?[0-9]+)p)[0-9]+$`)
)

func wholeDevice(name string) string {
	if m := partitionName.FindStringSubmatch(name); m != nil {
		if diskName.MatchString(m[1]) {
			return m[1] // auch z.B. sdp
		}
		return strings.TrimSuffix(m[1], "p")
	}
	return name
}

// mdstat reicht auch ohne lesbares sysfs für Mitglieder, Zustand und Fortschritt.
// Die Nummer hinter dem Gerätenamen ist keine verlässliche Slotnummer.
func parseMDStat(raw string) map[string]*raidArray {
	arrays := map[string]*raidArray{}
	var a *raidArray
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == ":" {
			a = nil
			if !mdName.MatchString(fields[0]) || len(fields) < 3 {
				continue
			}
			a = &raidArray{Name: fields[0], State: fields[2]}
			arrays[a.Name] = a
			for _, f := range fields[3:] {
				switch {
				case strings.HasPrefix(f, "raid"), f == "linear", f == "multipath":
					a.Level = f
				case f == "(read-only)", f == "(auto-read-only)":
					a.State = "readonly"
				default:
					if m := mdDevice.FindStringSubmatch(f); m != nil {
						role := "active"
						switch {
						case strings.Contains(m[2], "(F)"):
							role = "faulty"
						case strings.Contains(m[2], "(S)"):
							role = "spare"
						case strings.Contains(m[2], "(R)"):
							role = "replacement"
						}
						a.Members = append(a.Members, raidMember{Device: m[1], Role: role})
					}
				}
			}
			continue
		}
		if a == nil {
			continue
		}
		if m := mdCounts.FindStringSubmatch(line); m != nil {
			n, err := strconv.Atoi(m[1])
			k, err2 := strconv.Atoi(m[2])
			if err == nil && err2 == nil && k <= n && n <= 65535 {
				a.Expected, a.Active = n, &k
			}
		} else if m := mdSlots.FindStringSubmatch(line); m != nil && a.Expected == 0 {
			k := strings.Count(m[1], "U")
			a.Expected, a.Active = len(m[1]), &k
		}
		if m := mdSync.FindStringSubmatch(line); m != nil {
			a.Action = m[1]
			if a.Action == "recovery" {
				a.Action = "recover" // gleicher Name wie in sync_action
			}
			if p, err := strconv.ParseFloat(m[3], 64); err == nil && p <= 100 {
				a.Progress = &p
			}
		}
	}
	return arrays
}

func (a *raidArray) readSysfs(dir string) {
	a.Level = cmp.Or(readString(dir+"/level"), a.Level)
	switch a.Level {
	case "0", "1", "4", "5", "6", "10":
		a.Level = "raid" + a.Level
	}
	a.State = cmp.Or(readString(dir+"/array_state"), a.State)
	if n, err := strconv.Atoi(readString(dir + "/raid_disks")); err == nil && n > 0 && n <= 65535 {
		a.Expected = n
	}
	if n, err := strconv.Atoi(readString(dir + "/degraded")); err == nil && n >= 0 {
		a.Degraded = n
		if a.Expected > 0 && n <= a.Expected {
			active := a.Expected - n
			a.Active = &active
		}
	}
	switch action := readString(dir + "/sync_action"); action {
	case "idle":
		a.Action, a.Progress = "", nil
	case "recover", "resync", "check", "repair", "reshape", "frozen":
		if a.Action != action {
			a.Progress = nil
		}
		a.Action = action
	}
	if a.Action != "" {
		x, y, _ := strings.Cut(readString(dir+"/sync_completed"), "/")
		done, err := strconv.ParseUint(strings.TrimSpace(x), 10, 64)
		total, err2 := strconv.ParseUint(strings.TrimSpace(y), 10, 64)
		if err == nil && err2 == nil && total > 0 && done <= total {
			p := 100 * float64(done) / float64(total)
			a.Progress = &p
		}
	}

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		device, ok := strings.CutPrefix(e.Name(), "dev-")
		if !ok || device == "" {
			continue
		}
		path := dir + "/" + e.Name()
		flags := strings.Split(readString(path+"/state"), ",")
		slot := readString(path + "/slot")
		role := ""
		switch {
		case slices.Contains(flags, "faulty"), slices.Contains(flags, "blocked"):
			role = "faulty"
		case slices.Contains(flags, "in_sync"):
			role = "active"
		case slices.Contains(flags, "replacement"), slices.Contains(flags, "spare") && slot != "" && slot != "none":
			role = "replacement"
		case slices.Contains(flags, "spare"), slot == "none":
			role = "spare"
		}
		i := slices.IndexFunc(a.Members, func(m raidMember) bool { return m.Device == device })
		if i < 0 {
			a.Members = append(a.Members, raidMember{Device: device, Role: cmp.Or(role, "active")})
		} else if role != "" {
			a.Members[i].Role = role
		}
	}
}

func (a *raidArray) finish(root string) {
	active, faulty, replacements := 0, 0, 0
	for i, m := range a.Members {
		disk := wholeDevice(m.Device)
		if strings.HasPrefix(disk, "dm-") {
			if below := drivesBelow(root, disk); len(below) == 1 {
				disk = below[0]
			}
		}
		a.Members[i].Disk = disk
		switch m.Role {
		case "active":
			active++
		case "faulty":
			faulty++
		case "replacement":
			replacements++
		}
	}
	// RAID0 und linear haben in mdstat oft kein [Soll/Ist].
	inactive := a.State == "inactive" || a.State == "clear" || a.State == "broken"
	if a.Expected == 0 && (a.Level == "raid0" || a.Level == "linear") && !inactive {
		a.Expected = active
	}
	if a.Active == nil && a.Expected > 0 && len(a.Members) > 0 && !inactive {
		n := min(active, a.Expected)
		a.Active = &n
	}
	if a.Active != nil {
		a.Degraded = max(0, a.Expected-*a.Active)
	}
	// Ein fehlerhaftes Gerät oder ein bereits eingesetzter Ersatz
	// bekommt eine eigene Zeile und zählt nicht nochmals als fehlend.
	gaps := a.Degraded
	if a.Expected > 0 {
		// In mdstat kann das Ziel eines Rebuilds schon ohne (S) erscheinen.
		gaps = min(gaps, a.Expected-active)
	}
	a.Missing = max(0, gaps-faulty-replacements)
	switch {
	case inactive:
		a.Alert = "inactive"
	case a.Degraded > 0:
		a.Alert = "degraded"
	case faulty > 0:
		a.Alert = "faulty"
	case a.Action != "" && a.Action != "check":
		a.Alert = a.Action
	}
	slices.SortFunc(a.Members, func(x, y raidMember) int { return cmp.Compare(x.Device, y.Device) })
}

func readArrays(root string, fs []filesystem) []raidArray {
	arrays := parseMDStat(readString(root + "/proc/mdstat"))
	dirs, _ := filepath.Glob(root + "/sys/block/md*/md")
	for _, dir := range dirs {
		name := filepath.Base(filepath.Dir(dir))
		if !mdName.MatchString(name) {
			continue
		}
		if arrays[name] == nil {
			arrays[name] = &raidArray{Name: name}
		}
		arrays[name].readSysfs(dir)
	}
	if len(arrays) == 0 {
		return nil
	}
	// Die Belegung wurde schon für das Dashboard gemessen. Keine weiteren
	// statfs-Aufrufe, auch nicht bei Bind-Mounts oder unter LVM.
	for _, f := range fs {
		name := f.device
		if target, err := os.Readlink(root + "/sys/dev/block/" + f.dev); err == nil {
			name = filepath.Base(target)
		}
		seen := map[string]bool{}
		var visit func(string)
		visit = func(device string) {
			device = wholeDevice(device)
			if seen[device] {
				return
			}
			seen[device] = true
			if a := arrays[device]; a != nil {
				a.Mounts = append(a.Mounts, f)
			} else if strings.HasPrefix(device, "dm-") {
				slaves, _ := os.ReadDir(root + "/sys/block/" + device + "/slaves")
				for _, slave := range slaves {
					visit(slave.Name())
				}
			}
		}
		visit(name)
	}
	list := make([]raidArray, 0, len(arrays))
	for _, a := range arrays {
		if a.State == "clear" && a.Expected == 0 && len(a.Members) == 0 {
			continue // noch nicht eingerichtet
		}
		a.finish(root)
		list = append(list, *a)
	}
	slices.SortFunc(list, func(a, b raidArray) int { return cmp.Compare(a.Name, b.Name) })
	return list
}
