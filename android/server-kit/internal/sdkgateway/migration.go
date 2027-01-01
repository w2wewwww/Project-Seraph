package sdkgateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
)

// The gateway mutex serializes verification, nonce consumption, the bounded
// upstream request and final registry transaction. The source UUID is a
// verified owner snapshot, never a grant of access or a caller-selected owner.
func migrationOwnerUUID(state registryState, alias string) string {
	if owner := recordForRequestor(state, alias); owner >= 0 {
		return state.Devices[owner].UUID
	}
	return ""
}

func (g *Gateway) acceptMigrationVerification(output map[string]json.RawMessage, auth authenticated) error {
	var alias, xuid, token string
	if json.Unmarshal(output["src_uuid"], &alias) != nil || json.Unmarshal(output["src_x_uid"], &xuid) != nil || json.Unmarshal(output["migration_token"], &token) != nil || !migrationAlias(alias) || alias != "lilypad-"+xuid || !printableASCII(token, 1, 4096) {
		return errors.New("invalid verified migration identity")
	}
	next := g.registry.snapshot()
	if auth.actor < -1 || auth.actor >= len(next.Devices) {
		return errors.New("invalid verified migration actor")
	}
	source := migrationOwnerUUID(next, alias)
	for actor, device := range next.Devices {
		if actor != auth.actor && device.Pending != nil && device.Pending.Alias == alias {
			return errors.New("migration alias is reserved by another device key")
		}
	}
	hash := sha256.Sum256([]byte(token))
	digest := hex.EncodeToString(hash[:])
	expires := g.now().Unix() + timestampWindow
	if auth.actor >= 0 {
		for _, pending := range next.ConsumerMigrations {
			if pending.Alias == alias {
				return errors.New("migration alias is reserved by a consumer verification")
			}
		}
		next.Devices[auth.actor].Pending = &pendingMigration{Alias: alias, TokenSHA256: digest, Expires: expires, SourceOwnerUUID: source}
	} else {
		pending := consumerMigration{Alias: alias, TokenSHA256: digest, Expires: expires, SourceOwnerUUID: source}
		found := false
		for i := range next.ConsumerMigrations {
			if next.ConsumerMigrations[i].Alias == alias {
				next.ConsumerMigrations[i], found = pending, true
				break
			}
		}
		if !found {
			if len(next.ConsumerMigrations) >= maxConsumerMigrations {
				return errors.New("consumer migration ledger is full")
			}
			next.ConsumerMigrations = append(next.ConsumerMigrations, pending)
		}
	}
	// Validated credentials create a short-lived digest only. The old owner
	// and its account permissions remain unchanged until final upstream OK.
	return g.registry.commit(next)
}

// Fresh SDK HMAC completion has no requestor. The verified token authorizes
// this one transition; its authenticated body pins the installation public key.
func (g *Gateway) prepareConsumerMigration(fields map[string]string, auth *authenticated, next *registryState) (int, string) {
	if len(fields) != 4 || !migrationAlias(fields["src_uuid"]) || !printableASCII(fields["migration_token"], 1, 4096) || !printableASCII(fields["device_id"], 1, 128) {
		return http.StatusBadRequest, "invalid-consumer-migration-document"
	}
	public, err := parsePublicToken(fields["token"])
	if err != nil {
		return http.StatusBadRequest, "invalid-migration-public-key-token"
	}
	hash := sha256.Sum256([]byte(fields["migration_token"]))
	digest := hex.EncodeToString(hash[:])
	var proof *consumerMigration
	for i := range next.ConsumerMigrations {
		pending := &next.ConsumerMigrations[i]
		if pending.Alias == fields["src_uuid"] && pending.Expires > g.now().Unix() && hmac.Equal([]byte(pending.TokenSHA256), []byte(digest)) {
			proof = pending
			break
		}
	}
	if proof == nil {
		return http.StatusUnauthorized, "unverified-consumer-migration-transition"
	}
	if migrationOwnerUUID(*next, proof.Alias) != proof.SourceOwnerUUID {
		return http.StatusUnauthorized, "migration-source-owner-changed"
	}
	installation := installationID(g.settings.ConsumerKey, fields["device_id"], public)
	actor := -1
	for i, device := range next.Devices {
		if device.DeviceID == installation {
			if device.PublicKeyDER != public {
				return http.StatusUnauthorized, "migration-installation-mismatch"
			}
			actor = i
			break
		}
		if device.DeviceID == fields["device_id"] && device.PublicKeyDER == public {
			actor = i
		}
	}
	if actor < 0 {
		if len(next.Devices) >= maxDevices {
			return http.StatusTooManyRequests, "device-registry-full"
		}
		uuid, err := newDeviceUUID()
		if err != nil || recordForRequestor(*next, uuid) >= 0 {
			return http.StatusServiceUnavailable, "device-identity-generation-failed"
		}
		actor = len(next.Devices)
		next.Devices = append(next.Devices, deviceRecord{UUID: uuid, DeviceID: installation, PublicKeyDER: public, CreatedAt: g.now().Unix()})
	}
	if len(next.Devices[actor].Aliases) >= 8 && recordForRequestor(*next, proof.Alias) != actor {
		return http.StatusTooManyRequests, "migration-alias-registry-full"
	}
	auth.actor, auth.migrationAlias = actor, proof.Alias
	auth.migrationTokenSHA256, auth.migrationSourceUUID = digest, proof.SourceOwnerUUID
	return 0, ""
}

func (g *Gateway) prepareDeviceMigration(fields map[string]string, auth *authenticated, next *registryState) (int, string) {
	if auth.actor < 0 || auth.actor >= len(next.Devices) {
		return http.StatusUnauthorized, "no-authenticated-migration-installation"
	}
	pending := next.Devices[auth.actor].Pending
	hash := sha256.Sum256([]byte(fields["migration_token"]))
	digest := hex.EncodeToString(hash[:])
	if pending == nil || pending.Expires <= g.now().Unix() || len(fields) < 2 || len(fields) > 5 || fields["src_uuid"] != pending.Alias || !hmac.Equal([]byte(digest), []byte(pending.TokenSHA256)) || fields["dst_uuid"] != "" && fields["dst_uuid"] != next.Devices[auth.actor].UUID {
		return http.StatusUnauthorized, "unverified-migration-transition"
	}
	if migrationOwnerUUID(*next, pending.Alias) != pending.SourceOwnerUUID {
		return http.StatusUnauthorized, "migration-source-owner-changed"
	}
	for key := range fields {
		if key != "src_uuid" && key != "migration_token" && key != "dst_uuid" && key != "device_id" && key != "token" {
			return http.StatusBadRequest, "invalid-migration-field"
		}
	}
	_, hasDeviceID := fields["device_id"]
	_, hasPublicToken := fields["token"]
	if hasDeviceID || hasPublicToken {
		if !hasDeviceID || !hasPublicToken || !printableASCII(fields["device_id"], 1, 128) {
			return http.StatusBadRequest, "invalid-migration-installation"
		}
		public, err := parsePublicToken(fields["token"])
		if err != nil {
			return http.StatusBadRequest, "invalid-migration-public-key-token"
		}
		device := next.Devices[auth.actor]
		if public != device.PublicKeyDER || device.DeviceID != installationID(g.settings.ConsumerKey, fields["device_id"], public) && device.DeviceID != fields["device_id"] {
			return http.StatusUnauthorized, "migration-installation-mismatch"
		}
	}
	auth.migrationTokenSHA256, auth.migrationSourceUUID = digest, pending.SourceOwnerUUID
	return 0, ""
}

// Called only after the upstream response is HTTP 200 / result OK. Revalidate
// the proof, then atomically transfer only this alias and consume the proof.
// Device UUIDs/keys, unrelated aliases and other reservations never change.
func (g *Gateway) acceptMigrationCompletion(auth authenticated) error {
	next := g.registry.snapshot()
	if auth.actor < 0 || auth.actor >= len(next.Devices) {
		return errors.New("no authenticated migration installation")
	}
	alias, source := auth.migrationAlias, auth.migrationSourceUUID
	if alias == "" {
		pending := next.Devices[auth.actor].Pending
		if pending == nil || pending.Expires <= g.now().Unix() || pending.SourceOwnerUUID != source || !hmac.Equal([]byte(pending.TokenSHA256), []byte(auth.migrationTokenSHA256)) {
			return errors.New("no verified pending migration")
		}
		alias = pending.Alias
		next.Devices[auth.actor].Pending = nil
	} else {
		found := false
		retained := next.ConsumerMigrations[:0]
		for _, pending := range next.ConsumerMigrations {
			if pending.Alias == alias && pending.SourceOwnerUUID == source && pending.Expires > g.now().Unix() && hmac.Equal([]byte(pending.TokenSHA256), []byte(auth.migrationTokenSHA256)) {
				found = true
			} else {
				retained = append(retained, pending)
			}
		}
		if !found {
			return errors.New("no verified consumer migration")
		}
		next.ConsumerMigrations = retained
	}
	if migrationOwnerUUID(next, alias) != source {
		return errors.New("migration source owner changed")
	}
	owner := recordForRequestor(next, alias)
	if owner != auth.actor && len(next.Devices[auth.actor].Aliases) >= 8 {
		return errors.New("migration alias registry is full")
	}
	if owner >= 0 && owner != auth.actor {
		kept := next.Devices[owner].Aliases[:0]
		for _, bound := range next.Devices[owner].Aliases {
			if bound != alias {
				kept = append(kept, bound)
			}
		}
		next.Devices[owner].Aliases = kept
	}
	if owner != auth.actor {
		next.Devices[auth.actor].Aliases = append(next.Devices[auth.actor].Aliases, alias)
	}
	return g.registry.commit(next)
}
