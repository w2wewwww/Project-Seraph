package mastersync

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func syntheticSchema() *Schema {
	return &Schema{Classes: map[string]Class{
		"MasterSyntheticList": {Gen: "Object", Fields: [][2]string{{"items", "MasterSynthetic[]"}}},
		"MasterSynthetic":     {Gen: "VersionTolerant", Fields: [][2]string{{"id", "int"}, {"label", "string"}, {"chance", "float"}}},
	}}
}
func packRow(sizes []byte, payload []byte) []byte {
	b := []byte{1, 1, 0, 0, 0, byte(len(sizes))}
	b = append(b, sizes...)
	return append(b, payload...)
}
func TestMemoryPackDefaultsAndUTF8Length(t *testing.T) {
	label := []byte("同步")
	payload := make([]byte, 8)
	binary.LittleEndian.PutUint32(payload, uint32(^uint32(len(label))))
	binary.LittleEndian.PutUint32(payload[4:], 2)
	payload = append(payload, label...)
	raw := packRow([]byte{0, byte(len(payload)), 0}, payload)
	decoded, rows, err := DecodeMemoryPack(raw, "MasterSyntheticList", syntheticSchema())
	if err != nil || rows != 1 {
		t.Fatalf("decode: %d %v", rows, err)
	}
	var value struct {
		Items []struct {
			ID     int     `json:"id"`
			Label  string  `json:"label"`
			Chance float64 `json:"chance"`
		} `json:"items"`
	}
	if err = json.Unmarshal(decoded, &value); err != nil || value.Items[0].ID != 0 || value.Items[0].Label != "同步" || value.Items[0].Chance != 0 {
		t.Fatalf("defaults/label: %s %v", decoded, err)
	}
	for n := 0; n < len(raw); n++ {
		if _, _, err = DecodeMemoryPack(raw[:n], "MasterSyntheticList", syntheticSchema()); err == nil {
			t.Fatalf("accepted truncation %d", n)
		}
	}
	if _, _, err = DecodeMemoryPack(append(raw, 0), "MasterSyntheticList", syntheticSchema()); err == nil {
		t.Fatal("accepted trailing byte")
	}
	binary.LittleEndian.PutUint32(payload[4:], 3)
	if _, _, err = DecodeMemoryPack(packRow([]byte{0, byte(len(payload)), 0}, payload), "MasterSyntheticList", syntheticSchema()); err == nil {
		t.Fatal("accepted incorrect UTF16 length")
	}
}
func TestMemoryPackRejectsMalformedMembers(t *testing.T) {
	inf := make([]byte, 4)
	binary.LittleEndian.PutUint32(inf, math.Float32bits(float32(math.Inf(1))))
	cases := map[string][]byte{
		"member-consumption": packRow([]byte{3}, []byte{1, 0, 0, 0}),
		"member-boundary":    packRow([]byte{4}, []byte{1, 0}),
		"nonfinite":          packRow([]byte{0, 0, 4}, inf),
		"null-row":           {1, 1, 0, 0, 0, 255},
		"oversized-array":    {1, 0xff, 0xff, 0xff, 0x7f},
		"negative-size":      packRow([]byte{0xff}, nil),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := DecodeMemoryPack(raw, "MasterSyntheticList", syntheticSchema()); err == nil {
				t.Fatal("accepted malformed payload")
			}
		})
	}
	if _, _, err := DecodeMemoryPack([]byte{1, 0, 0, 0, 0}, "MasterUnsupportedList", syntheticSchema()); err == nil {
		t.Fatal("accepted missing schema")
	}
}
func TestMemoryPackVersionTolerantMembersKeepDeclaredBoundaries(t *testing.T) {
	// The first known member has one trailing byte inside its declared size.
	// The final member is unknown to this schema and must be skipped by size.
	payload := []byte{42, 0, 0, 0, 0xaa, 7, 8}
	raw := packRow([]byte{5, 0, 0, 2}, payload)
	decoded, rows, err := DecodeMemoryPack(raw, "MasterSyntheticList", syntheticSchema())
	if err != nil || rows != 1 {
		t.Fatalf("decode forward members: rows=%d err=%v", rows, err)
	}
	var value struct {
		Items []struct {
			ID     int     `json:"id"`
			Label  string  `json:"label"`
			Chance float64 `json:"chance"`
		} `json:"items"`
	}
	if err = json.Unmarshal(decoded, &value); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if len(value.Items) != 1 || value.Items[0].ID != 42 || value.Items[0].Label != "" || value.Items[0].Chance != 0 {
		t.Fatalf("unexpected forward-member values: %s", decoded)
	}
}
func candidateFixture(t *testing.T) (string, *Result) {
	t.Helper()
	dir := t.TempDir()
	raw := []byte("{\"items\":[{\"id\":1}]}\n")
	name := "MasterSynthetic.json"
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
		t.Fatal(err)
	}
	sha := SHA(raw)
	summary := SHA([]byte(name + ":" + sha + "\n"))
	return dir, &Result{SchemaVersion: 1, Kind: "seraph-android-master-sync", Complete: true, TableCount: 1, JSONTableCount: 1, TotalRows: 1, MasterSHA256: summary, FileListSHA256: summary, Catalog: CatalogRevision{ID: strings.Repeat("a", 40), MD5: strings.Repeat("b", 32)}, Files: []MasterFile{{Name: name, Bytes: int64(len(raw)), SHA256: sha, Rows: 1, Format: "memorypack"}}}
}
func TestCandidateCoverageAndActualContent(t *testing.T) {
	dir, result := candidateFixture(t)
	if err := ValidateCandidate(dir, result); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "MasterUnlisted.json"), []byte(`{"items":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCandidate(dir, result); err == nil {
		t.Fatal("accepted unlisted table")
	}
	if err := os.Remove(filepath.Join(dir, "MasterUnlisted.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, result.Files[0].Name), []byte(`{"items":[{"id":2}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCandidate(dir, result); err == nil {
		t.Fatal("accepted altered table")
	}
}
func TestCandidateSummaryMustDescribeLoadedTables(t *testing.T) {
	dir, result := candidateFixture(t)
	result.LegacyRetainedTables = []string{"MasterInvented"}
	if err := ValidateCandidate(dir, result); err == nil {
		t.Fatal("accepted incorrect legacy summary")
	}
	result.LegacyRetainedTables = nil
	result.TotalRows++
	if err := ValidateCandidate(dir, result); err == nil {
		t.Fatal("accepted incorrect row count")
	}
}
func TestReaderUnterminatedStringsFailWithoutPanic(t *testing.T) {
	for n := 0; n < 64; n++ {
		r := read([]byte(strings.Repeat("x", n)))
		r.zeroString(64)
		if r.err == nil {
			t.Fatalf("accepted unterminated length %d", n)
		}
	}
}
func TestOperationLockRejectsOverlapAndReleases(t *testing.T) {
	dir := t.TempDir()
	release, err := LockDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if extra, err := LockDirectory(dir); err == nil {
		extra()
		release()
		t.Fatal("accepted overlapping decoder")
	}
	release()
	release, err = LockDirectory(dir)
	if err != nil {
		t.Fatalf("lock remained after completion: %v", err)
	}
	release()
}

func TestInterruptedCandidateTemporaryFilesDoNotBlockRetry(t *testing.T) {
	dir, result := candidateFixture(t)
	if err := os.WriteFile(filepath.Join(dir, ".master-part-12345"), []byte("interrupted-write"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cleanCandidate(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{result.Files[0].Name, ".master-part-12345"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("unfinished file remains: %s", name)
		}
	}
	unknown := filepath.Join(dir, "unrelated-config.json")
	if err := os.WriteFile(unknown, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cleanCandidate(dir); err == nil {
		t.Fatal("accepted unrelated candidate file")
	}
	if _, err := os.Stat(unknown); err != nil {
		t.Fatal("removed unrelated file")
	}
}
