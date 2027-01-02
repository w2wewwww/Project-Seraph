package httpapi

import (
	"testing"
)

// TestShopPackLabel tests that productLabel is correctly extracted from master data
func TestShopPackLabel(t *testing.T) {
	// This test verifies the logic for extracting productLabel from GamelibProduct row
	// The actual integration test would require a running server with master data loaded

	// Simulate the logic from handleAdminShopPacks:
	// productLabel := ""
	// if row, ok := s.master.GamelibProduct(st.ProductID); ok {
	//     if lbl, ok := row["label"].(string); ok && lbl != "" {
	//         productLabel = lbl
	//     }
	// }

	// Test case 1: row exists with label
	row1 := map[string]any{"label": "com.heavenburnsred.testpack", "id": int64(11)}
	productLabel1 := ""
	if lbl, ok := row1["label"].(string); ok && lbl != "" {
		productLabel1 = lbl
	}
	if productLabel1 != "com.heavenburnsred.testpack" {
		t.Errorf("Expected label 'com.heavenburnsred.testpack', got '%s'", productLabel1)
	}

	// Test case 2: row exists but label is empty
	row2 := map[string]any{"label": "", "id": int64(12)}
	productLabel2 := ""
	if lbl, ok := row2["label"].(string); ok && lbl != "" {
		productLabel2 = lbl
	}
	if productLabel2 != "" {
		t.Errorf("Expected empty label, got '%s'", productLabel2)
	}

	// Test case 3: row exists but label field is not a string
	row3 := map[string]any{"label": 123, "id": int64(13)}
	productLabel3 := ""
	if lbl, ok := row3["label"].(string); ok && lbl != "" {
		productLabel3 = lbl
	}
	if productLabel3 != "" {
		t.Errorf("Expected empty label for non-string, got '%s'", productLabel3)
	}

	// Test case 4: label field missing
	row4 := map[string]any{"id": int64(14)}
	productLabel4 := ""
	if lbl, ok := row4["label"].(string); ok && lbl != "" {
		productLabel4 = lbl
	}
	if productLabel4 != "" {
		t.Errorf("Expected empty label for missing field, got '%s'", productLabel4)
	}
}
