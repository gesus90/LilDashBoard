package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// writeDemo schreibt die Oberfläche als statische Seite, die ohne Server läuft. Es
// wird nichts gemessen oder abgefragt: Alle Werte erfindet demoJS im Browser.
// Dieselbe Programmversion schreibt immer genau dieselben Dateien.
func writeDemo(dir string) error {
	page, _ := buildPage(true, false, chatDisabled)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, data := range map[string][]byte{"index.html": page, licenseFile: []byte(hanLicense)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	fmt.Println("Demo written to " + filepath.Join(dir, "index.html"))
	return nil
}

// demoJS ersetzt die API durch eine erfundene Aufnahme von drei
// Minuten im selben Format wie snapshot und processList: ruhig, ein Download, ein Rechenjob mit voller CPU und viel RAM,
// Ergebnis schreiben und hochladen, wieder ruhig. Alle Kurven sind über die Länge der
// Schleife periodisch, deshalb gibt es an ihrem Ende keinen Sprung. Welches Bild
// gerade läuft, hängt nur von der Uhrzeit ab, darum passen Verlauf und aktuelle Werte
// auch nach dem Neuladen zusammen.
const demoJS = `
'use strict';
(function () {
  var MIB = 1024 * 1024, GIB = 1024 * MIB, TIB = 1024 * GIB, MINUTE = 60000, HOUR = 60 * MINUTE, DAY = 24 * HOUR;
  var LOOP = 180, STEP = 2, FRAMES = LOOP / STEP; // Sekunden, Bilder im Takt der echten Messung
  var THREADS = 48, RAM = 128 * GIB;

  // Fester Zufallswert von 0 bis 1 für die Stelle i.
  function dice(i, seed) {
    var x = Math.sin(i * 12.9898 + seed * 78.233) * 43758.5453;
    return x - Math.floor(x);
  }
  function smooth(f) { f = Math.max(0, Math.min(1, f)); return f * f * (3 - 2 * f); }
  // Weiches Rauschen von 0 bis 1 mit einem neuen Wert alle size Sekunden. size muss
  // die Schleife ohne Rest teilen, dann schließt das Ende an den Anfang an.
  function noise(t, size, seed) {
    var n = LOOP / size, i = Math.floor(t / size), f = smooth(t / size - i);
    return dice(i % n, seed) * (1 - f) + dice((i + 1) % n, seed) * f;
  }
  // Steigt ab from in rise Sekunden auf 1 und fällt in fall Sekunden bis to auf 0.
  function phase(t, from, to, rise, fall) { return smooth((t - from) / rise) * smooth((to - t) / fall); }
  function record(fn) { return Array.from({ length: FRAMES }, function (_, i) { return fn(i * STEP); }); }
  // Folgt den Werten träge wie Temperatur und Load. Der Startwert ist der, bei dem
  // die Schleife genau dort endet, wo sie beginnt.
  function lag(list, seconds) {
    var keep = Math.exp(-STEP / seconds), v = 0;
    function run() { return list.map(function (x) { return v = v * keep + x * (1 - keep); }); }
    run();
    v /= 1 - Math.pow(keep, FRAMES);
    return run();
  }

  function download(t) { return phase(t, 22, 66, 9, 12); }
  function job(t) { return phase(t, 56, 124, 12, 16); }
  function upload(t) { return phase(t, 112, 154, 8, 14); }
  var tape = {
    cpu: record(function (t) {
      return 6 + 5 * noise(t, 12, 1) + 3 * noise(t, 4, 2) + 15 * download(t) + 9 * upload(t) + job(t) * (62 + 14 * noise(t, 10, 3) + 6 * noise(t, 4, 4));
    }),
    ram: record(function (t) { return 34 + 2 * noise(t, 20, 5) + 5 * download(t) + 38 * phase(t, 58, 148, 46, 26); }),
    rx: record(function (t) { return MIB * (9 + 22 * noise(t, 12, 10) + 14 * noise(t, 4, 11) + download(t) * (150 + 48 * noise(t, 6, 12)) + 30 * job(t) * noise(t, 10, 13)); }),
    tx: record(function (t) { return MIB * (6 + 20 * noise(t, 10, 20) + 12 * noise(t, 4, 21) + 24 * download(t) + upload(t) * (108 + 40 * noise(t, 6, 22))); }),
    r: record(function (t) { return MIB * (20 + 70 * noise(t, 12, 30) + 40 * noise(t, 4, 31) + job(t) * (260 + 460 * noise(t, 10, 32)) + 330 * upload(t)); }),
    w: record(function (t) { return MIB * (30 + 60 * noise(t, 10, 40) + 40 * noise(t, 4, 41) + 380 * download(t) * (0.7 + 0.5 * noise(t, 6, 42)) + 620 * phase(t, 104, 136, 8, 14)); }),
    procs: record(function (t) { return Math.round(868 + 14 * noise(t, 12, 50) + 96 * job(t)); }),
    containers: record(function (t) { return 23 + (t >= 54 && t < 140 ? 1 : 0) + (t >= 58 && t < 128 ? 2 : 0); }),
    cache: record(function (t) { return phase(t, 26, 158, 80, 18); }) // Zwischenspeicher des Jobs
  };
  tape.temp = lag(tape.cpu, 9).map(function (v, i) { return 35 + 0.46 * v + 1.5 * noise(i * STEP, 10, 60); });
  tape.load = [60, 300, 900].map(function (s) { return lag(tape.cpu.map(function (v) { return v / 100 * THREADS; }), s); });

  // Last aller Threads im Bild i. Im Mittel ergibt sie genau die Gesamtlast: Was bei 100 %
  // nicht mehr passt, verteilt sich auf die übrigen. Der zweite Thread eines Kerns hat weniger zu tun.
  function busy(core, t) { return 0.25 + 1.5 * noise(t, 12, 100 + core) * (0.5 + dice(core, 7)); }
  function threads(i) {
    var goal = tape.cpu[i] * THREADS, t = i * STEP, list = Array.from({ length: THREADS }, function (_, k) {
      var core = k % (THREADS / 2), second = k >= THREADS / 2;
      return busy(core, t) * (second ? 0.3 + 0.6 * dice(core, 8) : 1) * (0.85 + 0.3 * noise(t, 4, 200 + k));
    });
    for (var round = 0; round < 12; round++) {
      var full = list.filter(function (v) { return v >= 100; }).length, rest = 0;
      list.forEach(function (v) { if (v < 100) rest += v; });
      if (!rest) break;
      list = list.map(function (v) { return v >= 100 ? 100 : Math.min(100, v * (goal - 100 * full) / rest); });
    }
    return list;
  }
  // Erfundene CPU mit 24 Kernen. Der heißeste Kern hat die Temperatur der CPU.
  function processor(i) {
    var load = threads(i), n = THREADS / 2, cores = Array.from({ length: n }, function (_, c) { return busy(c, i * STEP); });
    var most = Math.max.apply(null, cores);
    return { model: 'Demo CPU 24C/48T', sockets: 1, uniform: true, max: 5.1, l1: 1.875 * MIB, l2: 24 * MIB, l3: 128 * MIB,
      groups: [{ kind: '', max: 5.1, cores: cores.map(function (v, c) {
        return { temp: tape.temp[i] - (most - v) * (4 + 0.09 * tape.cpu[i]), threads: [c, c + n].map(function (id) {
          return { id: id, load: load[id], ghz: 2.4 + 0.021 * load[id] };
        }) };
      }) }] };
  }
  // Aufteilung des RAM. Belegt der Job mehr, schrumpft der Zwischenspeicher.
  function memory(share) {
    var free = 1 - share, m = { used: share, avail: free, apps: 0.95 * share, shared: 0.03, buffers: 0.02, cache: 0.72 * free };
    m.free = 1 - m.apps - m.shared - m.buffers - m.cache;
    Object.keys(m).forEach(function (key) { m[key] *= RAM; });
    m.total = RAM;
    m.swapTotal = 16 * GIB;
    m.swapUsed = 2.1 * GIB;
    return m;
  }

  // Erfundene Prozesse: Name, Benutzer, Anzahl, Threads, RAM in MiB und Anteile an der
  // CPU-Last in Ruhe, beim Download, im Rechenjob und beim Upload.
  var CREW = [
    ['systemd', 'root', 1, 1, 14, 0.2, 0, 0, 0], ['systemd-journal', 'root', 1, 1, 96, 0.5, 0.2, 0, 0.2], ['systemd-udevd', 'root', 1, 1, 11, 0, 0, 0, 0],
    ['systemd-logind', 'root', 1, 1, 9, 0, 0, 0, 0], ['systemd-resolve', 'systemd-resolve', 1, 1, 14, 0.1, 0.2, 0, 0], ['systemd-timesyn', 'systemd-timesync', 1, 2, 8, 0, 0, 0, 0],
    ['dbus-daemon', 'messagebus', 1, 1, 6, 0.1, 0, 0, 0], ['cron', 'root', 1, 1, 3, 0, 0, 0, 0], ['rsyslogd', 'syslog', 1, 4, 7, 0.1, 0, 0, 0],
    ['sshd', 'root', 3, 1, 9, 0, 0, 0, 0], ['bash', 'demo', 4, 1, 6, 0, 0, 0, 0], ['tmux: server', 'demo', 1, 1, 8, 0.1, 0, 0, 0], ['htop', 'demo', 1, 1, 7, 0.8, 0, 0, 0],
    ['dockerd', 'root', 1, 46, 148, 1.1, 0.6, 0.3, 0.4], ['containerd', 'root', 1, 38, 82, 0.7, 0.3, 0.2, 0.2], ['containerd-shim', 'root', 23, 12, 13, 0.05, 0, 0, 0],
    ['nginx', 'www-data', 16, 1, 22, 0.12, 0.1, 0, 0.35], ['php-fpm', 'www-data', 24, 1, 74, 0.16, 0, 0, 0.05], ['postgres', 'postgres', 32, 1, 118, 0.14, 0.05, 0.05, 0.05],
    ['mariadbd', 'mysql', 1, 41, 2150, 1.6, 0.2, 0.2, 0.2], ['redis-server', 'redis', 3, 6, 64, 0.4, 0.1, 0, 0.1], ['node', 'demo', 6, 11, 210, 0.5, 0.1, 0, 0.1],
    ['python3', 'demo', 9, 4, 96, 0.2, 0.1, 0.1, 0], ['java', 'wiki', 1, 118, 4820, 2.4, 0.2, 0.3, 0.1], ['jellyfin', 'media', 1, 64, 1240, 2.2, 0.2, 0.2, 0.2],
    ['prometheus', 'monitor', 1, 26, 890, 0.9, 0.2, 0.2, 0.1], ['grafana', 'monitor', 1, 31, 240, 0.4, 0, 0, 0], ['smbd', 'root', 5, 1, 26, 0.15, 0.2, 0, 0.1],
    ['qemu-system-x86', 'libvirt', 2, 9, 8240, 2.6, 0.4, 0.5, 0.4], ['aria2c', 'media', 1, 8, 310, 0, 9, 0, 0], ['unpack', 'media', 4, 1, 180, 0, 2.2, 0, 0],
    ['rclone', 'backup', 1, 34, 420, 0, 0, 0, 7], ['restic', 'backup', 1, 28, 1650, 0.1, 0, 0, 5]
  ];
  var STARTED = 60; // Sekunde der Schleife, in der die 96 Prozesse des Rechenjobs starten
  function processes(now, i, mem) {
    var t = i * STEP, up = uptime(now), want = tape.procs[i], list = [];
    var jobs = Math.round(96 * job(t)), round = Math.floor(now / 1000 / LOOP);
    var parts = [1 + 0.6 * noise(t, 12, 300), download(t), job(t), upload(t)];
    function add(pid, name, user, load, rss, threads, state, age, kernel) {
      list.push({ pid: pid, name: name, user: user, cpu: load, rss: rss * MIB, state: state, threads: threads, age: age, kernel: !!kernel });
    }
    var pid = 1;
    CREW.forEach(function (c, k) {
      for (var n = 0; n < c[2]; n++) {
        var load = (c[5] * parts[0] + c[6] * parts[1] + c[7] * parts[2] + c[8] * parts[3]) * (0.4 + 1.2 * noise(t, 4, 310 + 7 * k + n)) * (n ? 0.3 + 0.9 * dice(n, k) : 1);
        add(pid, c[0], c[1], load, c[4] * (0.9 + 0.2 * dice(n, k + 40)), c[3], load > 1 ? 'R' : 'S', up - (k ? 4 + k * 0.7 + n * 37 * dice(k, 41) : 0));
        pid += k ? 3 + Math.round(90 * dice(pid, 42)) : 1400;
      }
    });
    add(28411, 'unpack', 'media', 0, 0, 1, 'Z', 5400 + now / 1000 % 3600);
    // Der Rechenjob: 96 Prozesse rechnen, einer sammelt die Ergebnisse im RAM.
    var merging = t >= STARTED && t < 150, first = 41000 + round % 200 * 100;
    if (merging) add(first - 1, 'assemble', 'demo', 0.3 + 1.4 * job(t), 40, 8, 'S', t - STARTED);
    for (var j = 0; j < jobs; j++) add(first + j, 'render', 'demo', 2.5 * (0.7 + 0.6 * noise(t, 4, 600 + j)), 20 + (340 + 160 * dice(j, 43)) * smooth((t - 60) / 46), 1, dice(j, 44) < 0.06 ? 'D' : 'R', Math.max(0, t - STARTED));
    [['kthreadd', 0], ['rcu_preempt', 0.05], ['kswapd0', 0], ['kcompactd0', 0], ['khugepaged', 0], ['nvme-wq', 0], ['md127_raid6', 0.3]].forEach(function (k, n) {
      add(n ? 14 + 3 * n : 2, k[0], 'root', k[1] * parts[0], 0, 1, k[1] ? 'S' : 'I', up, true);
    });
    ['ksoftirqd/', 'migration/', 'cpuhp/', 'idle_inject/'].forEach(function (name, k) {
      for (var n = 0; n < THREADS; n++) add(40 + 6 * n + k, name + n, 'root', k ? 0 : 0.01 * dice(n, 45), 0, 1, 'S', up, true);
    });
    // Untätige Kernel-Threads füllen auf die gemeldete Zahl auf.
    for (var n = 0; list.length < want; n++) add(400 + n, 'kworker/' + n % THREADS + ':' + Math.floor(n / THREADS) + (n % 3 ? '' : 'H-kblockd'), 'root', 0, 0, 1, 'I', up - 300 * dice(n, 46), true);
    // Zusammen passen alle zur gemeldeten CPU-Last und zum gemeldeten RAM. Was dort noch
    // fehlt, belegen die Datenbank und der Prozess, der die Ergebnisse sammelt.
    var load = 0, rest = 0.97 * mem.apps;
    list.forEach(function (p) { load += p.cpu; rest -= p.rss; });
    list.forEach(function (p) {
      p.cpu *= 0.96 * tape.cpu[i] / load;
      if (p.name === 'mariadbd') p.rss += merging ? Math.min(rest, 6 * GIB) : rest;
      if (p.name === 'assemble') p.rss += Math.max(0, rest - 6 * GIB);
    });
    return { threads: THREADS, hidden: false, list: list };
  }

  function uptime(now) { return 12 * 86400 + now / 1000 % (30 * 86400); }
  function loop(i) { return (i % FRAMES + FRAMES) % FRAMES; }
  function mean(list) { return list.reduce(function (a, b) { return a + b; }, 0) / list.length; }

  // Geprüft wird alle fünf Sekunden statt alle 30, sonst wären es zu wenige Punkte je
  // Schleife. Unter Last antworten die Dienste langsamer, fail sind die Zeitpunkte ohne Antwort.
  function service(now, name, seed, ms, busy, fail) {
    var last = Math.floor(now / 5000), n = LOOP / 5;
    var checks = Array.from({ length: 120 }, function (_, k) {
      var i = last - 119 + k, t = i % n * 5;
      return { t: i * 5000, ms: fail.indexOf(t) >= 0 ? null : ms * (0.7 + 0.35 * noise(t, 15, seed) + 0.25 * dice(i % n, seed + 1) + busy * job(t)) };
    });
    var up = checks[119].ms !== null;
    return { name: name, url: '', state: up ? 'up' : 'down', detail: up ? 'running' : 'timeout', checks: checks };
  }
  // Ein Zeitfenster, das sich bis zum Reset von from auf to Prozent füllt. Es läuft mit
  // der echten Uhr, denn ein Verbrauch, der in der Schleife wieder sinkt, wäre falsch.
  function quota(now, label, length, shift, from, to) {
    var begin = Math.floor((now - shift) / length) * length + shift;
    return { label: label, used: Math.round(from + (to - from) * (now - begin) / length), reset: begin + length, note: '' };
  }
  function provider(now, id, plan, extra, resets, windows) {
    return { id: id, state: 'ok', note: '', at: Math.floor(now / 300000) * 300000, plan: plan, extra: extra, resets: resets, windows: windows };
  }
  function drive(label, kind, share, total) {
    return { label: label, kind: kind, mount: label ? '/mnt/' + label : '/', used: share * total, total: total };
  }

  // Dateitypen wie nach dem täglichen Zählen um fünf Uhr UTC. list nennt je Gruppe Größe in
  // GiB und Anzahl, der Rest bis used ist nicht lesbar.
  function types(now, used, list) {
    var groups = {};
    ['image', 'audio', 'video', 'program', 'archive', 'source', 'document', 'database', 'other'].forEach(function (key, i) {
      groups[key] = { bytes: Math.round(list[2 * i] * GIB), files: list[2 * i + 1] };
      used -= list[2 * i];
    });
    return { at: Math.floor((now - 5 * HOUR) / DAY) * DAY + 5 * HOUR, locked: Math.round(used * GIB), groups: groups };
  }
  // Die md-Volumes erscheinen je einmal in der Speicherplatzkarte.
  var media = drive('Media', 'HDD', 9.8 / 14.9, 14.9e12), backup = drive('Backup', 'HDD', 0.31, 14.9e12);
  function drives() {
    var now = Date.now(), at = Math.floor(now / (30 * MINUTE)) * 30 * MINUTE, asleep = { state: 'skipped' };
    function members(names) {
      return names.map(function (name) { return { disk: name, device: name + '1', role: 'active' }; });
    }
    function hdd(name, hours, temp) {
      return { name: name, kind: 'HDD', model: 'Fjord 5', size: 5e12, firmware: 'F3.02', at: at,
        health: 'passed', passed: true, hours: hours, temp: temp, cycles: 144, types: asleep,
        reallocated: name === 'sdh' ? 2 : 0, pending: 0, uncorrectable: 0,
        alert: temp >= 55 ? 'hot' : name === 'sdh' ? 'sectors' : '' };
    }
    return { now: now, arrays: [
      { name: 'md0', level: 'raid5', state: 'clean', expected: 4, active: 3, degraded: 1, missing: 1,
        alert: 'degraded', members: members(['sdf', 'sdg', 'sde']), mounts: [media] },
      { name: 'md1', level: 'raid5', state: 'active', expected: 4, active: 4, degraded: 0, missing: 0,
        action: 'check', progress: 42.6, members: members(['sdb', 'sdc', 'sdd', 'sdh']), mounts: [backup] }
    ], drives: [
      hdd('sdb', 12137, 32), hdd('sdc', 12131, 33), hdd('sdd', 31745, 60), hdd('sde', 8050, 38),
      hdd('sdf', 8189, 44), hdd('sdg', 8118, 41), hdd('sdh', 12218, 35),
      { name: 'nvme0n1', kind: 'SSD', model: 'Orbit M1', size: 1e12, firmware: 'M1.04', at: at,
        health: 'passed', hours: 3510, temp: 38, wear: 6, spare: 100, written: 14.8e12, cycles: 76, unsafe: 2, media: 0, logEntries: 31,
        types: types(now, 0.42 * 915.8, [9.2, 96204, 1.1, 1420, 14.3, 312, 96.4, 412380, 71.8, 8214, 24.6, 1204511, 3.4, 48771, 41.2, 1932, 78.5, 733118]) },
      { name: 'nvme1n1', kind: 'SSD', model: 'Orbit Pro', size: 2e12, firmware: 'P2.08', at: at,
        health: 'worn', alert: 'worn', hours: 36214, temp: 51, wear: 102, spare: 74, written: 1.24e15, cycles: 612, unsafe: 17, media: 0, logEntries: 0,
        types: types(now, 0.7 * 1.79 * 1024, [212, 143902, 58.3, 9411, 486, 1871, 121, 288190, 164, 6402, 37.4, 2318664, 18.2, 61305, 94.1, 418, 86.7, 402917]) },
      { name: 'sda', kind: 'SSD', model: 'Pulse S1', size: 120e9, firmware: 'S1.07', at: at,
        health: 'passed', passed: true, hours: 7408, temp: 36, cycles: 318, reallocated: 0, pending: 0, uncorrectable: 0 },
      { name: 'sdi', kind: 'HDD', model: 'Fjord 20', size: 20e12, firmware: 'F3.02', at: at - 5 * HOUR,
        health: 'passed', passed: true, standby: true, standbyAt: at, hours: 7662, temp: 28, cycles: 574, types: asleep,
        reallocated: 0, pending: 0, uncorrectable: 0 },
      { name: 'sdj', kind: 'SSD', model: 'Pulse S5', size: 500e9, firmware: 'S5.07', at: at,
        health: 'passed', passed: true, hours: 2486, temp: 41, cycles: 64, reallocated: 0, pending: 0, uncorrectable: 0,
        types: types(now, 0.12 * 457.4, [9.8, 412009, 0.4, 2106, 6.1, 640, 0.9, 3318, 4.4, 1207, 0.3, 21440, 0.1, 866, 2.2, 74, 30.1, 918345]) }
    ] };
  }
  // Drei erfundene Geräte. Abmelden und Hinzufügen ändern nur diese Seite.
  function signedIn() {
    var now = Date.now();
    function device(id, name, chat, users, used) {
      return { id: id, name: name, current: id === 1, chat: chat, users: users, created: now - used - DAY, lastUsed: now - used };
    }
    var list = [device(1, 'Firefox · Linux', true, ['demo'], 0), device(2, 'Chrome · Android', true, [], 9 * MINUTE), device(3, 'Safari · iPad', false, ['demo'], 26 * HOUR)];
    return { devices: list, used: list.length, max: 10, canAdd: true };
  }
  function inviteCode() { return { code: 'DEMO-CODE', expiresAt: Date.now() + 10 * MINUTE }; }
  function logEntries() {
    var now = Date.now(), min = MINUTE;
    return [
      { time: new Date(now - 2 * min).toISOString(), event: 'settings.changed', scope: 'settings', outcome: 'ok', peer: '127.0.0.1', changes: { theme: 'light -> dark' } },
      { time: new Date(now - 9 * min).toISOString(), event: 'chat.login', scope: 'chat', outcome: 'ok', peer: '127.0.0.1' },
      { time: new Date(now - 10 * min).toISOString(), event: 'chat.code', scope: 'chat', outcome: 'ok', peer: '127.0.0.1' },
      { time: new Date(now - 12 * min).toISOString(), event: 'terminal.start', scope: 'terminal', outcome: 'ok', peer: '127.0.0.1' },
      { time: new Date(now - 18 * min).toISOString(), event: 'settings.changed', scope: 'settings', outcome: 'ok', peer: '127.0.0.1', changes: { sessionDays: '5 -> 30' } },
      { time: new Date(now - 25 * min).toISOString(), event: 'chat.login', scope: 'chat', outcome: 'ok', peer: '127.0.0.1' },
      { time: new Date(now - 26 * min).toISOString(), event: 'chat.login_failed', scope: 'chat', outcome: 'failed', peer: '127.0.0.1', reason: 'invalid_code' }
    ];
  }
  window.lilDemo = { status: status, drives: drives, log: logEntries, devices: signedIn, code: inviteCode, processes: function () {
    var now = Date.now(), i = loop(Math.floor(now / 1000 / STEP));
    return processes(now, i, memory(tape.ram[i] / 100));
  } };
  function status() {
    var now = Date.now(), frame = Math.floor(now / 1000 / STEP), i = loop(frame), count = 121;
    var history = { now: now, start: (frame - count + 1) * STEP * 1000, step: STEP * 1000, window: 4 * MINUTE };
    function past(list) { return Array.from({ length: count }, function (_, k) { return list[loop(frame - count + 1 + k)]; }); }
    ['cpu', 'ram', 'temp', 'rx', 'tx', 'r', 'w'].forEach(function (key) { history[key] = past(tape[key]); });
    var temps = history.temp;

    var today = new Date(now), day = 0.3 + 1.6 * (now % DAY) / DAY, month = day + 13.45;
    var spent = provider(now, 'openrouter', '', '');
    spent.credit = { day: day, week: day + 4.2, month: month, total: month + 61.3, limit: 40, left: 40 - month,
      period: 'month', reset: Date.UTC(today.getUTCFullYear(), today.getUTCMonth() + 1, 1) };

    return {
      host: 'demo',
      cpu: { pct: tape.cpu[i], avg: mean(history.cpu), peak: Math.max.apply(null, history.cpu), since: history.start, cores: THREADS / 2, threads: THREADS, ghz: 2.4 + 0.021 * tape.cpu[i] },
      hw: processor(i),
      mem: memory(tape.ram[i] / 100),
      modules: ['A', 'B', 'C', 'D', 'E', 'F', 'G', 'H'].map(function (slot) {
        return { slot: slot, size: RAM / 8, type: 'DDR5', ecc: true, maker: 'Demo', speed: 4800, rated: 5600, form: 'socketed', ranks: 2, volt: 1.1 };
      }),
      board: { slots: 16, filled: 8, channels: 8, timings: [{ type: 'DDR5', speed: 5600, cl: 46, rcd: 45, rp: 45, ras: 90, count: 8 }],
        active: [{ type: 'DDR5', speed: 4800, cl: 40, rcd: 39, rp: 39, ras: 77, count: 8 }] },
      temp: { now: tape.temp[i], min: Math.min.apply(null, temps), avg: mean(temps), max: Math.max.apply(null, temps) },
      net: { rx: tape.rx[i], tx: tape.tx[i] },
      io: { r: tape.r[i], w: tape.w[i] },
      // Größen wie nach dem Formatieren, Reihenfolge und Art wie im echten Dashboard:
      fs: [
        drive('', 'SSD', 0.42, 915.8 * GIB),
        drive('archive', 'HDD', 0.96, 18.13 * TIB),
        media, backup,
        drive('projects', 'SSD', 0.7, 1.79 * TIB),
        drive('cache', 'SSD', 0.12 + 0.06 * tape.cache[i], 457.4 * GIB),
        drive('boot', 'SSD', 0.23, 110.8 * GIB)
      ],
      uptime: uptime(now),
      load: tape.load.map(function (list) { return list[i]; }),
      procs: tape.procs[i],
      containers: tape.containers[i],
      history: history,
      services: [service(now, 'Cloud', 50, 42, 1.1, []), service(now, 'Media', 60, 18, 0.7, []),
        service(now, 'Wiki', 70, 9, 0.5, []), service(now, 'Backup', 80, 65, 1.6, [95, 100])],
      usage: [
        provider(now, 'codex', 'Plus', 'credits:250', { count: 2, until: (Math.floor(now / DAY) + 19) * DAY, note: '' },
          [quota(now, '5h', 5 * HOUR, 1.4 * HOUR, 12, 64), quota(now, '1w', 7 * DAY, 2.3 * DAY, 20, 71)]),
        provider(now, 'claude', 'Pro', '', { count: 1, until: (Math.floor(now / DAY) + 8) * DAY, note: '' },
          [quota(now, '5h', 5 * HOUR, 3.1 * HOUR, 48, 97), quota(now, '7d', 7 * DAY, 5.6 * DAY, 15, 82)]),
        provider(now, 'agy', '', '', { count: null, until: 0, note: 'bothunreported' },
          [quota(now, '5h', 5 * HOUR, 0.2 * HOUR, 3, 38), quota(now, '1w', 7 * DAY, 0.8 * DAY, 9, 45)]),
        provider(now, 'zai', 'Max', '', null,
          [quota(now, '5h', 5 * HOUR, 2.5 * HOUR, 8, 78), quota(now, '1w', 7 * DAY, 3.2 * DAY, 24, 93)]),
        spent
      ]
    };
  }
})();
`
