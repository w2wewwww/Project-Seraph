package mastersync

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const masterTypesFile = ".save-sync-master-types"
const maxMasterTypesBytes = 2 << 20

type masterTypesEvidence struct {
	Format       string            `json:"format"`
	SourceKind   string            `json:"sourceKind"`
	SourceSHA256 string            `json:"sourceSha256"`
	Files        map[string]string `json:"files"`
	Schema       *Schema           `json:"schema"`
}

// The schema has already been derived from the verified APK's native metadata.
// Keep its exact serialized bytes in Result so Java does not reserialize hashes.
func setMasterTypes(result *Result, schema *Schema) error {
	proof := masterTypesEvidence{Format: "lilypad-master-types/1", SourceKind: "il2cpp-metadata",
		SourceSHA256: result.MetadataSHA256, Files: map[string]string{}, Schema: schema}
	for _, file := range result.Files {
		if strings.HasSuffix(file.Name, ".json") {
			proof.Files[file.Name] = file.SHA256
		}
	}
	raw, err := json.Marshal(proof)
	if err != nil || len(raw) > maxMasterTypesBytes {
		return fmt.Errorf("master-type-evidence-size")
	}
	result.MasterTypesJSON, result.MasterTypesSHA256 = string(raw), SHA(raw)
	return validateMasterTypes(result)
}

func validateMasterTypes(result *Result) error {
	if result.MasterTypesJSON == "" && result.MasterTypesSHA256 == "" {
		return nil // Older completed updates retain their exact-payload validation.
	}
	raw := []byte(result.MasterTypesJSON)
	if len(raw) == 0 || len(raw) > maxMasterTypesBytes || !hex64.MatchString(result.MasterTypesSHA256) || SHA(raw) != result.MasterTypesSHA256 {
		return fmt.Errorf("master-type-evidence-digest")
	}
	var proof masterTypesEvidence
	decoder := json.NewDecoder(strings.NewReader(result.MasterTypesJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&proof); err != nil {
		return fmt.Errorf("master-type-evidence-json:%w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("master-type-evidence-trailing-json")
	}
	if proof.Format != "lilypad-master-types/1" || proof.SourceKind != "il2cpp-metadata" ||
		!hex64.MatchString(proof.SourceSHA256) || proof.SourceSHA256 != result.MetadataSHA256 || proof.Schema == nil || len(proof.Schema.Classes) == 0 {
		return fmt.Errorf("master-type-evidence-identity")
	}
	count := 0
	for _, file := range result.Files {
		if strings.HasSuffix(file.Name, ".json") {
			count++
			if proof.Files[file.Name] != file.SHA256 {
				return fmt.Errorf("master-type-evidence-file-binding")
			}
		}
	}
	if count == 0 || len(proof.Files) != count {
		return fmt.Errorf("master-type-evidence-file-coverage")
	}
	return nil
}
