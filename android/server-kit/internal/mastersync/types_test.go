package mastersync

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMasterTypeEvidencePublicationPreservesPayloadIdentity(t *testing.T) {
	dir, result := candidateFixture(t)
	result.MetadataSHA256 = strings.Repeat("a", 64)
	beforeMaster, beforeFiles := result.MasterSHA256, result.FileListSHA256
	if err := setMasterTypes(result, syntheticSchema()); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCandidate(dir, result); err != nil {
		t.Fatal("unpublished candidate rejected", err)
	}
	if err := os.WriteFile(filepath.Join(dir, masterTypesFile), []byte(result.MasterTypesJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCandidate(dir, result); err != nil {
		t.Fatal("published evidence rejected", err)
	}
	if result.MasterSHA256 != beforeMaster || result.FileListSHA256 != beforeFiles || result.TableCount != 1 || result.JSONTableCount != 1 {
		t.Fatal("type evidence changed raw payload identity")
	}
	if err := os.WriteFile(filepath.Join(dir, masterTypesFile), []byte(result.MasterTypesJSON+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCandidate(dir, result); err == nil {
		t.Fatal("changed companion evidence accepted")
	}
}

func TestMasterTypeEvidenceRefusesChangedCoverageSourceAndBytes(t *testing.T) {
	for _, edit := range []struct {
		name   string
		change func(*masterTypesEvidence)
	}{
		{"source", func(p *masterTypesEvidence) { p.SourceSHA256 = strings.Repeat("b", 64) }},
		{"file", func(p *masterTypesEvidence) { p.Files["MasterSynthetic.json"] = strings.Repeat("b", 64) }},
		{"missing", func(p *masterTypesEvidence) { delete(p.Files, "MasterSynthetic.json") }},
		{"extra", func(p *masterTypesEvidence) { p.Files["MasterExtra.json"] = strings.Repeat("b", 64) }},
		{"schema", func(p *masterTypesEvidence) { p.Schema = nil }},
	} {
		t.Run(edit.name, func(t *testing.T) {
			dir, result := candidateFixture(t)
			result.MetadataSHA256 = strings.Repeat("a", 64)
			if err := setMasterTypes(result, syntheticSchema()); err != nil {
				t.Fatal(err)
			}
			var proof masterTypesEvidence
			if err := json.Unmarshal([]byte(result.MasterTypesJSON), &proof); err != nil {
				t.Fatal(err)
			}
			edit.change(&proof)
			raw, err := json.Marshal(proof)
			if err != nil {
				t.Fatal(err)
			}
			result.MasterTypesJSON, result.MasterTypesSHA256 = string(raw), SHA(raw)
			if err := ValidateCandidate(dir, result); err == nil {
				t.Fatal("invalid evidence accepted")
			}
		})
	}
	dir, result := candidateFixture(t)
	if err := os.WriteFile(filepath.Join(dir, masterTypesFile), []byte("unbound"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCandidate(dir, result); err == nil {
		t.Fatal("older result accepted an unbound companion file")
	}
}
