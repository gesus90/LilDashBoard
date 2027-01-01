package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Echte Signatur des LVFS vom 31.12.2026. Signiert ist nur die Prüfsumme, deshalb
// genügt sie ohne den Katalog selbst.
func TestLVFSSignature(t *testing.T) {
	raw, err := os.ReadFile("testdata/lvfs.p7")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	digest, _ := hex.DecodeString("c3e606cc01098d6d0d7931e4dc08ec5f5b1170378e9ff0e83c5df06c98f614be")
	roots := newCatalog("").roots
	signed, err := verifyPKCS7(block.Bytes, digest, roots)
	if err != nil || !signed.Equal(time.Date(2026, time.December, 31, 17, 48, 43, 0, time.UTC)) {
		t.Fatal(signed, err)
	}
	wrong := bytes.Clone(digest)
	wrong[0]++
	if _, err := verifyPKCS7(block.Bytes, wrong, roots); err == nil {
		t.Error("accepted another catalog")
	}
	if _, err := verifyPKCS7(block.Bytes, digest, x509.NewCertPool()); err == nil {
		t.Error("accepted an unknown root")
	}
	// Kein einzelnes verändertes Byte darf zu einem Absturz oder einer anderen Zeit führen.
	for i := range block.Bytes {
		der := bytes.Clone(block.Bytes)
		der[i] ^= 0x20
		if at, err := verifyPKCS7(der, digest, roots); err == nil && !at.Equal(signed) {
			t.Fatalf("byte %d changed the signing time", i)
		}
		verifyPKCS7(der[:i], digest, roots)
	}
}

// testSigner bildet die Signatur des LVFS mit eigenem Stammschlüssel nach.
type testSigner struct {
	key   *rsa.PrivateKey
	cert  *x509.Certificate
	roots *x509.CertPool
}

func newSigner(t *testing.T, usage x509.ExtKeyUsage) testSigner {
	t.Helper()
	make := func(serial int64, name string, parent *x509.Certificate, signer *rsa.PrivateKey) (*x509.Certificate, *rsa.PrivateKey) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true,
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
		if parent == nil {
			tmpl.IsCA, tmpl.KeyUsage, tmpl.ExtKeyUsage = true, x509.KeyUsageCertSign, nil
			parent, signer = tmpl, key
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
		if err != nil {
			t.Fatal(err)
		}
		cert, _ := x509.ParseCertificate(der)
		return cert, key
	}
	ca, caKey := make(1, "Test CA", nil, nil)
	leaf, key := make(2, "Test", ca, caKey)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return testSigner{key, leaf, roots}
}

func (s testSigner) jcat(t *testing.T, catalog []byte, at time.Time) []byte {
	t.Helper()
	der := func(v any, params string) asn1.RawValue {
		b, err := asn1.MarshalWithParams(v, params)
		if err != nil {
			t.Fatal(err)
		}
		return asn1.RawValue{FullBytes: b}
	}
	type attribute struct {
		Type   asn1.ObjectIdentifier
		Values []asn1.RawValue `asn1:"set"`
	}
	sum := sha256.Sum256(catalog)
	attributes := der([]attribute{
		{oidContentType, []asn1.RawValue{der(oidData, "")}},
		{oidSigningTime, []asn1.RawValue{der(at.UTC(), "utc")}},
		{oidDigest, []asn1.RawValue{der(sum[:], "")}},
	}, "set").FullBytes
	hash := sha256.Sum256(attributes)
	signature, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	attributes[0] = 0xa0
	type name struct {
		Issuer asn1.RawValue
		Serial *big.Int
	}
	type signer struct {
		Version    int
		ID         name
		Digest     pkix.AlgorithmIdentifier
		Attributes asn1.RawValue
		Algorithm  pkix.AlgorithmIdentifier
		Signature  []byte
	}
	signedData := der(struct {
		Version      int
		Digests      []pkix.AlgorithmIdentifier `asn1:"set"`
		Content      struct{ Type asn1.ObjectIdentifier }
		Certificates asn1.RawValue
		Signers      []signer `asn1:"set"`
	}{1, []pkix.AlgorithmIdentifier{{Algorithm: oidSHA256}}, struct{ Type asn1.ObjectIdentifier }{oidData},
		asn1.RawValue{Class: asn1.ClassContextSpecific, IsCompound: true, Bytes: s.cert.Raw},
		[]signer{{1, name{asn1.RawValue{FullBytes: s.cert.RawIssuer}, s.cert.SerialNumber}, pkix.AlgorithmIdentifier{Algorithm: oidSHA256},
			asn1.RawValue{FullBytes: attributes}, pkix.AlgorithmIdentifier{Algorithm: oidRSA}, signature}}}, "")
	p7 := der(struct {
		Type    asn1.ObjectIdentifier
		Content asn1.RawValue
	}{oidSignedData, asn1.RawValue{Class: asn1.ClassContextSpecific, IsCompound: true, Bytes: signedData.FullBytes}}, "")

	type blob struct {
		Kind int
		Data string
	}
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	json.NewEncoder(zw).Encode(map[string]any{"Items": []any{map[string]any{"Blobs": []blob{
		{1, hex.EncodeToString(sum[:])},
		{3, "-----BEGIN PKCS7-----\nAAAA\n-----END PKCS7-----\n"}, // wie ML-DSA: nicht lesbar, zählt nicht
		{3, string(pem.EncodeToMemory(&pem.Block{Type: "PKCS7", Bytes: p7.FullBytes}))},
	}}}})
	zw.Close()
	return append(out.Bytes(), "IHATECDN"...) // so endet die echte Datei
}

func pack(t *testing.T, data []byte) []byte {
	t.Helper()
	zw, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	return zw.EncodeAll(data, nil)
}

func TestCatalogDownload(t *testing.T) {
	raw, err := os.ReadFile("testdata/lvfs.xml")
	if err != nil {
		t.Fatal(err)
	}
	signer := newSigner(t, x509.ExtKeyUsageCodeSigning)
	catalog, now := pack(t, raw), time.Now().Truncate(time.Second)
	signature, status := signer.jcat(t, catalog, now), 200
	var log []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Nur Programmname und ETag, nichts über Server oder Laufwerke.
		for name := range r.Header {
			if name != "User-Agent" && name != "Accept-Encoding" && name != "If-None-Match" {
				t.Errorf("unexpected header %s", name)
			}
		}
		if r.Method != "GET" || r.URL.RawQuery != "" || r.UserAgent() != "LilDashBoard/"+version+" (Linux)" {
			t.Errorf("unexpected request %s %s %s", r.Method, r.URL, r.UserAgent())
		}
		etag := `"` + hex.EncodeToString(signature[len(signature)-40:len(signature)-8]) + `"`
		w.Header().Set("ETag", etag)
		switch {
		case status == 302:
			http.Redirect(w, r, "/elsewhere", 302)
		case status != 200:
			w.WriteHeader(status)
		case r.Header.Get("If-None-Match") == etag:
			log = append(log, "304")
			w.WriteHeader(304)
		case r.URL.Path == "/firmware.xml.zst.jcat":
			log = append(log, "signature")
			w.Write(signature)
		case r.URL.Path == "/firmware.xml.zst":
			log = append(log, "catalog")
			w.Write(catalog)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	root := t.TempDir()
	nvmeFixture(t, root, "nvme0n1", "SAMSUNG MZVLB512HBJQ-000L7", "4M2QEXF7", "0x144d", "0xa808")
	driveFixture(t, root, map[string]string{"/sys/class/dmi/id/sys_vendor": "LENOVO\n"})
	c := newCatalog(filepath.Join(t.TempDir(), "cache", "lvfs.json"))
	c.url, c.roots, c.root = server.URL+"/firmware.xml.zst", signer.roots, root
	key := firmwareDisks(root)[0].key
	check := func(desc string, newest time.Time, reason, requests string) {
		t.Helper()
		log = nil
		r := c.check(context.Background(), newest)
		if r.Reason != reason || strings.Join(log, " ") != requests {
			t.Errorf("%s: got %q after %q", desc, r.Reason, log)
		}
		if ok := r.Drives[key] == "update" && len(r.Drives) == 1 && r.Catalog.Equal(now); ok != (reason == "") {
			t.Errorf("%s: unexpected result %v", desc, r)
		}
	}
	check("first", time.Time{}, "", "signature catalog")
	check("unchanged", now, "", "304")
	check("older than known", now.Add(time.Second), "signature", "304")
	if err := os.WriteFile(c.cache, []byte(`{"etag":"x","signature":"AAAA","catalog":"AAAA"}`), 0600); err != nil {
		t.Fatal(err)
	}
	check("damaged cache", now, "", "signature catalog")
	now = now.Add(time.Second)
	signature = signer.jcat(t, catalog, now)
	check("signed again", now, "", "signature")

	for _, code := range []int{302, 404, 500} {
		status = code
		check("status", now, "network", "")
	}
	status = 200
	good := catalog
	catalog = append(bytes.Clone(good), 0)
	signature = signer.jcat(t, append(bytes.Clone(good), 1), now)
	check("wrong checksum", now, "signature", "signature catalog")
	signature = newSigner(t, x509.ExtKeyUsageCodeSigning).jcat(t, catalog, now)
	check("foreign key", now, "signature", "signature catalog")
	other := newSigner(t, x509.ExtKeyUsageServerAuth)
	c.roots, signature = other.roots, other.jcat(t, good, now)
	catalog = good
	check("certificate for another purpose", now, "signature", "signature catalog")
	c.roots = signer.roots
	for _, body := range []string{"", "<html>", `<components><component>`, `<other/>`} {
		catalog = pack(t, []byte(body))
		signature = signer.jcat(t, catalog, now)
		check("broken catalog "+body, now, "failed", "signature catalog")
	}
	signature = make([]byte, maxSignature+1)
	check("signature too large", now, "failed", "signature")
	server.Close()
	check("offline", now, "network", "")

	c.root = t.TempDir()
	if r := c.check(context.Background(), now); r.Reason != "nonvme" {
		t.Error("catalog requested without a drive to check")
	}
}

func TestCatalogLimits(t *testing.T) {
	// 129 MiB Leerzeichen schrumpfen auf wenige Kilobyte.
	bomb := pack(t, append([]byte("<components>"), bytes.Repeat([]byte(" "), maxUnpacked+1<<20)...))
	if _, err := matchCatalog(bomb, nil, nil); err == nil {
		t.Error("unpacked without limit")
	}
	zw, _ := zstd.NewWriter(nil, zstd.WithWindowSize(2*maxWindow), zstd.WithSingleSegment(false))
	var out bytes.Buffer
	zw.Reset(&out)
	zw.Write(bytes.Repeat([]byte("<a/>"), maxWindow))
	zw.Close()
	if _, err := matchCatalog(out.Bytes(), nil, nil); !errors.Is(err, zstd.ErrWindowSizeExceeded) {
		t.Error("window not limited:", err)
	}
}
