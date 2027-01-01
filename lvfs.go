package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed"
	"encoding/asn1"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Der Linux Vendor Firmware Service (LVFS) veröffentlicht einen signierten
// Katalog, den auch fwupd nutzt. Nur diese beiden Dateien werden geladen, nie
// Firmware. Die Anfrage enthält keine Angaben zu Server oder Laufwerken, der
// Abgleich läuft lokal. Der gzip-Katalog wäre unvollständig.
const (
	catalogURL   = "https://cdn.fwupd.org/downloads/firmware.xml.zst"
	signatureExt = ".jcat"

	// Anfang 2027 sind es 2 MB, entpackt 21 MB und ein Fenster von 8 MiB.
	maxCatalog   = 16 << 20
	maxUnpacked  = 128 << 20
	maxWindow    = 16 << 20
	maxSignature = 1 << 20 // gepackt und entpackt

	catalogTimeout = 2 * time.Minute
)

// Der Stammschlüssel des LVFS, unverändert aus fwupd (data/pki/LVFS-CA.pem).
// fwupd prüft damit dieselbe Signatur. Die zweite, mit ML-DSA-87, bleibt außen vor.
//
//go:embed lvfs/LVFS-CA.pem
var lvfsCA []byte

// firmwareResult ist das Ergebnis eines Checks. Laufwerke ohne sicheres Ergebnis
// fehlen in Drives. Bei einem Reason gab es keinen Abgleich.
type firmwareResult struct {
	Drives  map[string]string
	Reason  string
	Catalog time.Time // Zeitpunkt der geprüften Signatur
}

var (
	errNetwork   = errors.New("catalog unavailable")
	errSignature = errors.New("catalog signature invalid")
)

type firmwareCatalog struct {
	url   string
	cache string // leer = nichts speichern
	roots *x509.CertPool
	http  *http.Client
	root  string // Wurzel von /sys und /proc, für Tests
}

func newCatalog(cache string) *firmwareCatalog {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(lvfsCA) {
		panic("invalid LVFS certificate") // fest eingebettet
	}
	return &firmwareCatalog{url: catalogURL, cache: cache, roots: roots, http: &http.Client{
		// Keine Umleitung auf einen anderen Server, das CDN antwortet direkt.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// check lädt den Katalog nur, wenn es ein Laufwerk zum Abgleichen gibt. newest ist
// die Signaturzeit des letzten Katalogs, ein älterer wird nicht mehr angenommen.
func (c *firmwareCatalog) check(ctx context.Context, newest time.Time) firmwareResult {
	// Niedriger Vorrang wie beim Zählen der Dateitypen, der Thread endet mit der Goroutine.
	runtime.LockOSThread()
	syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10)

	defer debug.FreeOSMemory() // der Abgleich braucht kurz rund 25 MB

	disks := firmwareDisks(c.root)
	if len(disks) == 0 {
		return firmwareResult{Reason: "nonvme", Catalog: newest}
	}
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	packed, signed, err := c.load(ctx, newest)
	var results map[string]string
	if err == nil {
		results, err = matchCatalog(packed, disks, readHardwareIDs(c.root))
	}
	switch {
	case errors.Is(err, errNetwork):
		return firmwareResult{Reason: "network", Catalog: newest}
	case errors.Is(err, errSignature):
		return firmwareResult{Reason: "signature", Catalog: newest}
	case err != nil:
		return firmwareResult{Reason: "failed", Catalog: newest}
	}
	return firmwareResult{Drives: results, Catalog: signed}
}

// catalogCache liegt als eine Datei vor, damit Katalog, Signatur und ETag immer
// zusammenpassen. Vertraut wird ihr nicht, die Signatur gilt bei jedem Lesen neu.
type catalogCache struct {
	ETag      string `json:"etag"` // der Signaturdatei
	Signature []byte `json:"signature"`
	Catalog   []byte `json:"catalog"`
}

func (c *firmwareCatalog) load(ctx context.Context, newest time.Time) ([]byte, time.Time, error) {
	var old catalogCache
	if f, err := os.Open(c.cache); err == nil {
		// Base64 braucht ein Drittel mehr Platz.
		err = json.NewDecoder(io.LimitReader(f, 2*(maxCatalog+maxSignature))).Decode(&old)
		f.Close()
		if _, bad := verifyCatalog(old.Signature, old.Catalog, c.roots); err != nil || bad != nil {
			old = catalogCache{}
		}
	}
	// Die kleine Signaturdatei zeigt, ob es einen neuen Katalog gibt.
	signature, etag, err := c.fetch(ctx, c.url+signatureExt, old.ETag, maxSignature)
	if err != nil {
		return nil, time.Time{}, err
	}
	next := old
	if signature != nil {
		next = catalogCache{etag, signature, old.Catalog}
		if _, err := verifyCatalog(signature, old.Catalog, c.roots); err != nil {
			if next.Catalog, _, err = c.fetch(ctx, c.url, "", maxCatalog); err != nil {
				return nil, time.Time{}, err
			}
		}
	}
	signed, err := verifyCatalog(next.Signature, next.Catalog, c.roots)
	if err != nil {
		return nil, signed, err
	}
	if signed.Before(newest) {
		return nil, signed, fmt.Errorf("%w: older than the last one", errSignature)
	}
	if signature != nil && c.cache != "" {
		saveJSON(c.cache, next) // ohne Cache lädt der nächste Check eben neu
	}
	return next.Catalog, signed, nil
}

// fetch liefert bei unverändertem ETag weder Daten noch Fehler.
func (c *firmwareCatalog) fetch(ctx context.Context, url, etag string, limit int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "LilDashBoard/"+version+" (Linux)")
	req.Header.Set("Accept-Encoding", "identity") // Prüfsumme und Limit gelten für die Datei selbst
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", errNetwork, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotModified && etag != "" {
		return nil, etag, nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%w: %s", errNetwork, res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", errNetwork, err)
	}
	if int64(len(data)) > limit {
		return nil, "", errors.New("catalog too large")
	}
	return data, res.Header.Get("ETag"), nil
}

// verifyCatalog prüft die Jcat-Datei nach den Regeln von fwupd: Die Prüfsumme muss
// stimmen und eine Signatur muss zum Stammschlüssel führen. Zurück kommt deren Zeit.
func verifyCatalog(jcat, catalog []byte, roots *x509.CertPool) (signed time.Time, err error) {
	fail := func(reason string) (time.Time, error) {
		return time.Time{}, fmt.Errorf("%w: %s", errSignature, reason)
	}
	zr, err := gzip.NewReader(bytes.NewReader(jcat))
	if err != nil {
		return fail("not a gzip file")
	}
	zr.Multistream(false) // dahinter hängt das CDN eine Kennung an
	var file struct {
		Items []struct {
			Blobs []struct {
				Kind int // 1 = SHA-256, 3 = PKCS #7
				Data string
			}
		}
	}
	if json.NewDecoder(io.LimitReader(zr, maxSignature)).Decode(&file) != nil || len(file.Items) != 1 {
		return fail("unexpected file")
	}
	sum, hashed := sha256.Sum256(catalog), false
	for _, blob := range file.Items[0].Blobs {
		if blob.Kind == 1 {
			if blob.Data != hex.EncodeToString(sum[:]) {
				return fail("wrong checksum")
			}
			hashed = true
		}
	}
	if !hashed {
		return fail("no checksum")
	}
	for _, blob := range file.Items[0].Blobs {
		if blob.Kind != 3 {
			continue
		}
		if block, _ := pem.Decode([]byte(blob.Data)); block != nil {
			if signed, err := verifyPKCS7(block.Bytes, sum[:], roots); err == nil {
				return signed, nil
			}
		}
	}
	return fail("no valid signature")
}

var (
	oidSignedData  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidData        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidContentType = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 3}
	oidDigest      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 4}
	oidSigningTime = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 5}
	oidSHA256      = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidRSA         = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
)

// verifyPKCS7 prüft eine abgesetzte Signatur nach RFC 5652 und nimmt nur die eine
// Form an, die der LVFS nutzt: ein Unterzeichner, RSA mit SHA-256 und signierte
// Attribute. Die Kryptografie selbst stammt aus der Standardbibliothek.
func verifyPKCS7(der, digest []byte, roots *x509.CertPool) (signed time.Time, err error) {
	bad := errors.New("unsupported or invalid PKCS #7 signature")
	var outer struct {
		Type    asn1.ObjectIdentifier
		Content asn1.RawValue `asn1:"explicit,tag:0"`
	}
	var data struct {
		Version      int
		Digests      []pkix.AlgorithmIdentifier `asn1:"set"`
		Content      struct{ Type asn1.ObjectIdentifier }
		Certificates asn1.RawValue `asn1:"optional,tag:0"`
		Signers      []struct {
			Version int
			ID      struct {
				Issuer asn1.RawValue
				Serial *big.Int
			}
			Digest     pkix.AlgorithmIdentifier
			Attributes asn1.RawValue `asn1:"optional,tag:0"`
			Algorithm  pkix.AlgorithmIdentifier
			Signature  []byte
		} `asn1:"set"`
	}
	if rest, err := asn1.Unmarshal(der, &outer); err != nil || len(rest) != 0 || !outer.Type.Equal(oidSignedData) {
		return signed, bad
	}
	if rest, err := asn1.Unmarshal(outer.Content.Bytes, &data); err != nil || len(rest) != 0 ||
		!data.Content.Type.Equal(oidData) || len(data.Signers) != 1 {
		return signed, bad
	}
	signer := data.Signers[0]
	if !signer.Digest.Algorithm.Equal(oidSHA256) || !signer.Algorithm.Algorithm.Equal(oidRSA) || len(signer.Attributes.FullBytes) == 0 {
		return signed, bad
	}

	// Signiert ist die Liste der Attribute mit der Kennung SET statt [0].
	attributes := bytes.Clone(signer.Attributes.FullBytes)
	attributes[0] = 0x31
	var list []struct {
		Type   asn1.ObjectIdentifier
		Values []asn1.RawValue `asn1:"set"`
	}
	if rest, err := asn1.UnmarshalWithParams(attributes, &list, "set"); err != nil || len(rest) != 0 {
		return signed, bad
	}
	seen := map[string]bool{}
	for _, a := range list {
		if len(a.Values) != 1 || seen[a.Type.String()] {
			return signed, bad
		}
		seen[a.Type.String()] = true
		value, ok := a.Values[0].FullBytes, true
		switch {
		case a.Type.Equal(oidContentType):
			var kind asn1.ObjectIdentifier
			_, err := asn1.Unmarshal(value, &kind)
			ok = err == nil && kind.Equal(oidData)
		case a.Type.Equal(oidDigest):
			var sum []byte
			_, err := asn1.Unmarshal(value, &sum)
			ok = err == nil && bytes.Equal(sum, digest)
		case a.Type.Equal(oidSigningTime):
			_, err := asn1.Unmarshal(value, &signed)
			ok = err == nil && !signed.After(time.Now().Add(24*time.Hour))
		}
		if !ok {
			return signed, bad
		}
	}
	if !seen[oidContentType.String()] || !seen[oidDigest.String()] || signed.IsZero() {
		return signed, bad
	}

	certs, err := x509.ParseCertificates(data.Certificates.Bytes)
	if err != nil {
		return signed, err
	}
	for _, cert := range certs {
		if cert.SerialNumber.Cmp(signer.ID.Serial) != 0 || !bytes.Equal(cert.RawIssuer, signer.ID.Issuer.FullBytes) {
			continue
		}
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}); err != nil {
			return signed, err
		}
		return signed, cert.CheckSignature(x509.SHA256WithRSA, attributes, signer.Signature)
	}
	return signed, bad
}

// matchCatalog liest den geprüften Katalog Eintrag für Eintrag, im Speicher
// bleiben nur die Treffer.
func matchCatalog(packed []byte, disks []firmwareDisk, hardware map[string]bool) (map[string]string, error) {
	zr, err := zstd.NewReader(bytes.NewReader(packed), zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(maxWindow))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	matches := make([][]component, len(disks))
	found := false
	for dec := xml.NewDecoder(io.LimitReader(zr, maxUnpacked)); ; {
		token, err := dec.Token()
		if err == io.EOF && found {
			break
		}
		if err != nil {
			return nil, err
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "component" {
			found = found || ok && start.Name.Local == "components"
			continue
		}
		var c component
		if err := dec.DecodeElement(&c, &start); err != nil {
			return nil, err
		}
		for i, disk := range disks {
			if c.provides(disk.guids) {
				matches[i] = append(matches[i], c)
			}
		}
	}
	results := map[string]string{}
	for i, disk := range disks {
		if status := disk.status(matches[i], hardware); status != "" {
			results[disk.key] = status
		}
	}
	return results, nil
}
