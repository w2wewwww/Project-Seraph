package master

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func compatibilitySchema() masterSchema {
	return masterSchema{Classes: map[string]masterClass{
		"MasterSyntheticList": {Gen: "Object", Fields: [][2]string{{"items", "MasterSynthetic[]"}}},
		"MasterSynthetic": {Gen: "VersionTolerant", Fields: [][2]string{
			{"id", "long"}, {"rate", "float"}, {"amount", "float"}, {"limit", "ulong"}, {"precise", "double"},
			{"nested", "SyntheticValue[]"}, {"label", "string"}, {"flag", "bool"}, {"category", "SyntheticCategory"}}},
		"SyntheticValue": {Gen: "Object", Fields: [][2]string{{"count", "int"}, {"factor", "float"}}},
	}, Enums: []string{"SyntheticCategory"}}
}

func writeCompatibilityProof(t *testing.T, dir string, schema masterSchema) masterTypes {
	t.Helper()
	files := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !masterGameNamePattern.MatchString(entry.Name()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(raw)
		files[entry.Name()] = hex.EncodeToString(digest[:])
	}
	proof := masterTypes{Format: masterTypesFormat, SourceKind: "dump-cs", SourceSHA256: strings.Repeat("a", 64), Files: files, Schema: schema}
	saveCompatibilityProof(t, dir, proof)
	return proof
}

func saveCompatibilityProof(t *testing.T, dir string, proof masterTypes) {
	t.Helper()
	raw, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	writeCompatibilityFile(t, dir, MasterTypesFile, string(raw))
}

func writeCompatibilityFile(t *testing.T, dir, name, raw string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
}

func loadCompatibilityFixture(t *testing.T, raw string, typed bool) (*Data, string) {
	t.Helper()
	dir := t.TempDir()
	writeCompatibilityFile(t, dir, "MasterSynthetic.json", raw)
	if typed {
		writeCompatibilityProof(t, dir, compatibilitySchema())
	}
	d, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return d, dir
}

func requireMasterCompatibility(t *testing.T, d *Data) Compatibility {
	t.Helper()
	c := d.Compatibility()
	if c.Error != "" || !masterDigestPattern.MatchString(c.DataSHA256) || !masterDigestPattern.MatchString(c.TypesSHA256) {
		t.Fatal("compatibility unavailable", c)
	}
	return c
}

func TestMasterCompatibilityIgnoresReportsFormattingAndExactNumberSpelling(t *testing.T) {
	a, dir := loadCompatibilityFixture(t, `{"items":[{"id":9007199254740993,"rate":1e-2,"label":"same"}]}`, false)
	writeCompatibilityFile(t, dir, "_decode-report.json", `{"tables":1,"tool":"fixture"}`)
	b, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := loadCompatibilityFixture(t, "{\n  \"items\": [{\"label\":\"same\",\"rate\":0.0100,\"id\":9007199254740993}]\n}", false)
	x, y, z := requireMasterCompatibility(t, a), requireMasterCompatibility(t, b), requireMasterCompatibility(t, c)
	if a.Fingerprint() == b.Fingerprint() || b.Fingerprint() == c.Fingerprint() || b.FileCount() != 2 || y.TableCount != 1 || x != y || y != z {
		t.Fatal("raw identity or exact game semantics lost", x, y, z)
	}
}

func TestMasterCompatibilityCanonicalEnvelopeStable(t *testing.T) {
	_, dir := loadCompatibilityFixture(t, `{"items":[{"rate":0.0500,"label":"<same>&内容","id":9007199254740993}]}`, false)
	writeCompatibilityFile(t, dir, "MasterEmpty.json", `{"items":[]}`)
	writeCompatibilityFile(t, dir, "_report.json", `{"tables":2}`)
	d, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := requireMasterCompatibility(t, d)
	// This pins the original whole-tree canonical envelope, including UTF-8
	// string escaping and an exact integer larger than float64's integer range.
	if c.DataSHA256 != "29ccd3c8411fa40737ef5cdd6a371f63031a53c2aa5cdf4321301dd168773f80" || c.TableCount != 2 {
		t.Fatal("canonical master fingerprint contract changed", c)
	}
}

const pcCompatibilityJSON = `{"items":[{"id":9007199254740993,"rate":0.05000000074505806,"amount":7.199999809265137,"limit":18446744073709551615,"precise":1.2345678901234567,"nested":[{"count":2,"factor":0.05000000074505806}],"label":"same","flag":true,"category":2}]}`
const phoneCompatibilityJSON = `{"items":[{"category":2,"flag":true,"label":"same","nested":[{"factor":0.05,"count":2}],"precise":1.2345678901234567,"limit":18446744073709551615,"amount":7.2,"rate":0.05,"id":9007199254740993}]}`

func TestMasterCompatibilityDeclaredNativeFloatsAndExactIntegers(t *testing.T) {
	a, _ := loadCompatibilityFixture(t, pcCompatibilityJSON, true)
	b, _ := loadCompatibilityFixture(t, phoneCompatibilityJSON, true)
	x, y := requireMasterCompatibility(t, a), requireMasterCompatibility(t, b)
	if x != y || x.Mode != "typed-json" || x.ProofStatus != "verified" || a.Fingerprint() == b.Fingerprint() {
		t.Fatal("same native floats refused or raw identity replaced", x, y)
	}
	for _, d := range []*Data{a, b} {
		row := d.files["MasterSynthetic"].Items[0]
		if _, ok := row["rate"].(float64); !ok {
			t.Fatal("compatibility normalization changed business row numbers", row["rate"])
		}
		nested := row["nested"].([]any)[0].(map[string]any)
		if _, ok := nested["factor"].(float64); !ok {
			t.Fatal("compatibility normalization changed nested business rows", nested)
		}
	}
	for _, change := range []struct{ name, before, after string }{
		{"float-bits", `"rate":0.05`, `"rate":0.051`},
		{"exact-id", "9007199254740993", "9007199254740994"},
		{"exact-unsigned", "18446744073709551615", "18446744073709551614"},
		{"double-bits", "1.2345678901234567", "1.2345678901234569"},
		{"nested-value", `"count":2`, `"count":3`},
		{"string", `"label":"same"`, `"label":"different"`},
		{"null", `"label":"same"`, `"label":null`},
		{"boolean", `"flag":true`, `"flag":false`},
		{"enum", `"category":2`, `"category":3`},
	} {
		t.Run(change.name, func(t *testing.T) {
			d, _ := loadCompatibilityFixture(t, strings.Replace(phoneCompatibilityJSON, change.before, change.after, 1), true)
			c := requireMasterCompatibility(t, d)
			if c.DataSHA256 == x.DataSHA256 || c.TypesSHA256 != x.TypesSHA256 {
				t.Fatal("real value change was hidden", c)
			}
		})
	}
	plainA, _ := loadCompatibilityFixture(t, pcCompatibilityJSON, false)
	plainB, _ := loadCompatibilityFixture(t, phoneCompatibilityJSON, false)
	if requireMasterCompatibility(t, plainA).DataSHA256 == requireMasterCompatibility(t, plainB).DataSHA256 {
		t.Fatal("unproven numbers were guessed to be float32")
	}
}

func TestMasterCompatibilityIntegerSpellingAndRanges(t *testing.T) {
	base, _ := loadCompatibilityFixture(t, `{"items":[{"id":9223372036854775807,"limit":18446744073709551615,"category":2147483647,"nested":[{"count":-2147483648}]}]}`, true)
	want := requireMasterCompatibility(t, base)
	for _, raw := range []string{
		`{"items":[{"id":9223372036854775807.000,"limit":18446744073709551615.0,"category":2147483647e0,"nested":[{"count":-2147483648.0}]}]}`,
		`{"items":[{"id":9.223372036854775807e18,"limit":1.8446744073709551615e19,"category":2.147483647E9,"nested":[{"count":-2.147483648e9}]}]}`,
	} {
		d, _ := loadCompatibilityFixture(t, raw, true)
		if got := requireMasterCompatibility(t, d); got != want {
			t.Fatal("exact integral decimal or exponent spelling changed the data fingerprint", got, want)
		}
	}
	zero, _ := loadCompatibilityFixture(t, `{"items":[{"id":0,"limit":0}]}`, true)
	for _, raw := range []string{`{"items":[{"id":-0,"limit":-0}]}`, `{"items":[{"id":0e1,"limit":-0.0}]}`} {
		d, _ := loadCompatibilityFixture(t, raw, true)
		if requireMasterCompatibility(t, d) != requireMasterCompatibility(t, zero) {
			t.Fatal("integer zero spelling changed the data fingerprint")
		}
	}
	for _, raw := range []string{
		`{"items":[{"id":9223372036854775808}]}`,
		`{"items":[{"id":9.223372036854775808e18}]}`,
		`{"items":[{"id":-9223372036854775809}]}`,
		`{"items":[{"limit":18446744073709551616}]}`,
		`{"items":[{"limit":1.8446744073709551616e19}]}`,
		`{"items":[{"limit":-1}]}`,
		`{"items":[{"id":1.01}]}`,
		`{"items":[{"id":1e-1}]}`,
		`{"items":[{"category":2147483648}]}`,
		`{"items":[{"nested":[{"count":-2147483649}]}]}`,
	} {
		d, _ := loadCompatibilityFixture(t, raw, true)
		if d.Compatibility().Error == "" {
			t.Fatal("out-of-range or fractional declared integer was accepted", raw)
		}
	}
}

func TestMasterCompatibilityEvidenceRefusesInvalidBindingsAndTypes(t *testing.T) {
	for _, change := range []struct {
		name string
		edit func(masterTypes)
	}{
		{"stale-file", func(p masterTypes) { p.Files["MasterSynthetic.json"] = strings.Repeat("b", 64) }},
		{"missing-file", func(p masterTypes) { delete(p.Files, "MasterSynthetic.json") }},
		{"extra-file", func(p masterTypes) { p.Files["MasterExtra.json"] = strings.Repeat("b", 64) }},
		{"unknown-field-type", func(p masterTypes) {
			p.Schema.Classes["MasterSynthetic"] = masterClass{Gen: "Object", Fields: [][2]string{{"id", "Unknown"}}}
		}},
		{"unknown-field", func(p masterTypes) {
			p.Schema.Classes["MasterSynthetic"] = masterClass{Gen: "Object", Fields: [][2]string{{"id", "long"}}}
		}},
		{"duplicate-field", func(p masterTypes) {
			p.Schema.Classes["MasterSynthetic"] = masterClass{Gen: "Object", Fields: [][2]string{{"id", "long"}, {"id", "long"}}}
		}},
		{"nonempty-untyped", func(p masterTypes) { delete(p.Schema.Classes, "MasterSyntheticList") }},
	} {
		t.Run(change.name, func(t *testing.T) {
			d, dir := loadCompatibilityFixture(t, phoneCompatibilityJSON, true)
			proof := writeCompatibilityProof(t, dir, compatibilitySchema())
			change.edit(proof)
			saveCompatibilityProof(t, dir, proof)
			reloaded, err := Load(dir)
			if err != nil {
				t.Fatal("bad sync evidence stopped game loading", err)
			}
			if reloaded.Compatibility().Error == "" || reloaded.Compatibility().ProofStatus != "invalid" || reloaded.Fingerprint() != d.Fingerprint() {
				t.Fatal("invalid evidence accepted or changed raw identity", reloaded.Compatibility())
			}
		})
	}
	for _, raw := range []string{
		`{"items":[{"id":9007199254740993,"id":9007199254740994}]}`,
		`{"items":[{"id":9223372036854775808}]}`,
		`{"items":[{"id":1,"rate":"0.05"}]}`,
		`{"items":[{"id":1,"rate":1e50}]}`,
		`{"items":[{"id":1,"nested":[{"count":2147483648}]}]}`,
		`{"items":[{"id":1,"future":0.05}]}`,
	} {
		d, _ := loadCompatibilityFixture(t, raw, true)
		if d.Compatibility().Error == "" {
			t.Fatal("ambiguous or incorrectly typed content accepted", raw)
		}
	}
	for _, raw := range []string{`{`, `{"format":"lilypad-master-types/1","format":"lilypad-master-types/1"}`} {
		_, dir := loadCompatibilityFixture(t, phoneCompatibilityJSON, false)
		writeCompatibilityFile(t, dir, MasterTypesFile, raw)
		d, err := Load(dir)
		if err != nil || d.Compatibility().Error == "" || d.Compatibility().ProofStatus != "invalid" {
			t.Fatal("invalid proof bypassed sync checks", err, d.Compatibility())
		}
	}
	_, dir := loadCompatibilityFixture(t, phoneCompatibilityJSON, true)
	proofRaw, err := os.ReadFile(filepath.Join(dir, MasterTypesFile))
	if err != nil {
		t.Fatal(err)
	}
	writeCompatibilityFile(t, dir, MasterTypesFile, strings.Replace(string(proofRaw), `["items","MasterSynthetic[]"]`, `["items","MasterSynthetic[]","ignored"]`, 1))
	d, err := Load(dir)
	if err != nil || d.Compatibility().Error == "" {
		t.Fatal("extra field tuple member was silently discarded", err)
	}
}

func TestMasterCompatibilityTypesEmptyLegacyAndOrdering(t *testing.T) {
	a, dir := loadCompatibilityFixture(t, phoneCompatibilityJSON, true)
	writeCompatibilityFile(t, dir, "MasterLegacy.json", `{"items":[]}`)
	proof := writeCompatibilityProof(t, dir, compatibilitySchema())
	b, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if requireMasterCompatibility(t, b).TableCount != 2 {
		t.Fatal("empty legacy table lost")
	}
	proof.Schema.Classes["MasterSynthetic"].Fields[1][1] = "double"
	saveCompatibilityProof(t, dir, proof)
	c, err := Load(dir)
	if err != nil || requireMasterCompatibility(t, b).TypesSHA256 == requireMasterCompatibility(t, c).TypesSHA256 {
		t.Fatal("real schema change was hidden", err)
	}
	x, _ := loadCompatibilityFixture(t, `{"items":[{"id":1},{"id":2}]}`, true)
	y, _ := loadCompatibilityFixture(t, `{"items":[{"id":2},{"id":1}]}`, true)
	if requireMasterCompatibility(t, x).DataSHA256 == requireMasterCompatibility(t, y).DataSHA256 {
		t.Fatal("record ordering was discarded")
	}
	x, _ = loadCompatibilityFixture(t, `{"items":[{"id":1,"rate":-0}]}`, true)
	y, _ = loadCompatibilityFixture(t, `{"items":[{"id":1,"rate":0}]}`, true)
	if requireMasterCompatibility(t, x).DataSHA256 == requireMasterCompatibility(t, y).DataSHA256 {
		t.Fatal("native float sign bit was discarded")
	}
	if a.Compatibility().TableCount != 1 {
		t.Fatal("loaded snapshot changed when the disk table set changed")
	}
}

func TestMasterCompatibilitySnapshotChangesOnlyAfterSuccessfulReload(t *testing.T) {
	d, dir := loadCompatibilityFixture(t, phoneCompatibilityJSON, true)
	before, rawBefore := requireMasterCompatibility(t, d), d.Fingerprint()
	writeCompatibilityFile(t, dir, "MasterSynthetic.json", strings.Replace(phoneCompatibilityJSON, "9007199254740993", "9007199254740994", 1))
	writeCompatibilityProof(t, dir, compatibilitySchema())
	if !reflect.DeepEqual(d.Compatibility(), before) || d.Fingerprint() != rawBefore {
		t.Fatal("disk update changed the active master snapshot")
	}
	reloaded, err := Load(dir)
	if err != nil || requireMasterCompatibility(t, reloaded).DataSHA256 == before.DataSHA256 || reloaded.Fingerprint() == rawBefore {
		t.Fatal("reload did not adopt new data", err)
	}
}

func TestSuppliedMasterCompatibility(t *testing.T) {
	local, peer := os.Getenv("LILYPAD_DATA_DIR"), os.Getenv("LILYPAD_MASTER_COMPATIBILITY_PEER")
	if local == "" || peer == "" {
		t.Skip("requires two supplied decoded master directories with type evidence")
	}
	a, err := Load(local)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Load(peer)
	if err != nil {
		t.Fatal(err)
	}
	x, y := requireMasterCompatibility(t, a), requireMasterCompatibility(t, b)
	if x.Mode != "typed-json" || x != y {
		t.Fatal("supplied master game data or field types differ", x, y)
	}
	t.Logf("%d game tables; data %s; types %s; raw byte identities equal: %t", x.TableCount, x.DataSHA256, x.TypesSHA256, a.Fingerprint() == b.Fingerprint())
}
