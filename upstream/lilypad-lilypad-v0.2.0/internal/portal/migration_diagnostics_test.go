package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type diagnosticMigrationStore struct {
	Store
	lookupError error
	badHash     bool
	unverified  bool
}

func (s diagnosticMigrationStore) FindByMigrationCode(ctx context.Context, code string) (CredentialRecord, error) {
	if s.lookupError != nil {
		return CredentialRecord{}, s.lookupError
	}
	record, err := s.Store.FindByMigrationCode(ctx, code)
	if s.badHash {
		record.MigrationPasswordHash = "synthetic-invalid-stored-hash"
	}
	if s.unverified {
		record.EmailVerified = false
	}
	return record, err
}

func TestMigrationFailureDiagnosticsPreservePrivacyAndErrorSemantics(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	registered, err := NewService(store, nil, "", false).Register(ctx, "migration-diagnostics@example.invalid", "synthetic-login-password")
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.GetCredentialByEmail(ctx, "migration-diagnostics@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	storageError := errors.New("synthetic-private-backend-detail")
	validWire := clientMigrationForm(registered.MigrationPassword)
	for _, tc := range []struct {
		name, code, wire, reason string
		store                    diagnosticMigrationStore
		wantError                error
	}{
		{"unknown code", "synthetic-missing-code", validWire, "code-not-found", diagnosticMigrationStore{Store: store}, ErrInvalidCredentials},
		{"invalid encoding", registered.MigrationCode, "synthetic!invalid!wire", "invalid-password-encoding", diagnosticMigrationStore{Store: store}, ErrInvalidCredentials},
		{"oversized decoded password", registered.MigrationCode, clientMigrationForm(strings.Repeat("x", 1025)), "invalid-password-input", diagnosticMigrationStore{Store: store}, ErrInvalidCredentials},
		{"wrong password", registered.MigrationCode, clientMigrationForm("synthetic-wrong-password"), "password-mismatch", diagnosticMigrationStore{Store: store}, ErrInvalidCredentials},
		{"invalid stored hash", registered.MigrationCode, validWire, "credential-store-failure", diagnosticMigrationStore{Store: store, badHash: true}, ErrInvalidCredentials},
		{"storage unavailable", registered.MigrationCode, validWire, "credential-store-failure", diagnosticMigrationStore{Store: store, lookupError: storageError}, storageError},
		{"email unverified", registered.MigrationCode, validWire, "email-not-verified", diagnosticMigrationStore{Store: store, unverified: true}, ErrNotVerified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := NewService(tc.store, nil, "", true)
			xuid, failure := service.ResolveMigration(ctx, tc.code, tc.wire)
			if xuid != "" || !errors.Is(failure, tc.wantError) || migrationFailureReason(fmt.Errorf("wrapped: %w", failure)) != tc.reason {
				t.Fatalf("migration failure lost reason or error semantics: %v", failure)
			}
			if failure.Error() != "portal: migration failed" {
				t.Fatal("migration error exposed underlying details")
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			body, err := json.Marshal(map[string]string{"migration_code": tc.code, "migration_password": tc.wire})
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/migration/code/verify", bytes.NewReader(body))
			request.Header.Set("Authorization", `OAuth xoauth_requestor_id="synthetic-private-requestor"`)
			response := httptest.NewRecorder()
			NewShim(service, nil, logger).Routes().ServeHTTP(response, request)
			requireShimFailure(t, response)
			var responseFields map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &responseFields); err != nil || len(responseFields) != 3 || response.Code != http.StatusOK {
				t.Fatal("migration diagnostics changed the generic client failure")
			}
			var entry map[string]any
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil || len(entry) != 4 || entry["level"] != "WARN" || entry["msg"] != "shim migration verify failed" || entry["reason"] != tc.reason || entry["time"] == nil {
				t.Fatal("migration failure log did not contain only its finite reason")
			}
			for _, sensitive := range []string{tc.code, tc.wire, registered.MigrationPassword, registered.XUID, record.Email, record.PasswordHash, record.MigrationPasswordHash, storageError.Error(), "synthetic-private-requestor", "synthetic-invalid-stored-hash"} {
				if strings.Contains(logs.String(), sensitive) || strings.Contains(response.Body.String(), sensitive) {
					t.Fatal("migration diagnostic exposed a credential, identity or storage detail")
				}
			}
			for _, requestor := range []string{"synthetic-private-requestor", "lilypad-" + registered.XUID} {
				if _, err := store.XUIDForRequestor(ctx, requestor); !errors.Is(err, ErrNotFound) {
					t.Fatal("failed migration established an account binding")
				}
			}
		})
	}
	// Classifying failures must retain the accepted normalization and wire form.
	xuid, err := NewService(store, nil, "", false).ResolveMigration(ctx, " "+strings.ToLower(registered.MigrationCode)+" ", validWire)
	if err != nil || xuid != registered.XUID {
		t.Fatal("migration diagnostics rejected a valid normalized takeover")
	}
}

func TestMigrationPreconditionDiagnosticsStayGeneric(t *testing.T) {
	for _, tc := range []struct {
		name, body, reason string
		service            *Service
	}{
		{"malformed document", `{"migration_code":"synthetic-private-code","migration_password":5}`, "invalid-migration-document", NewService(NewMemoryStore(), nil, "", false)},
		{"service unavailable", `{"migration_code":"synthetic-private-code","migration_password":"synthetic-private-wire"}`, "migration-service-unavailable", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/migration/code/verify", strings.NewReader(tc.body))
			NewShim(tc.service, nil, slog.New(slog.NewJSONHandler(&logs, nil))).Routes().ServeHTTP(response, request)
			requireShimFailure(t, response)
			var entry map[string]any
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil || len(entry) != 4 || entry["reason"] != tc.reason {
				t.Fatal("migration precondition reason was missing or exposed additional fields")
			}
			if strings.Contains(logs.String(), "synthetic-private") {
				t.Fatal("migration precondition diagnostic exposed submitted fields")
			}
		})
	}
}
