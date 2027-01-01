package sdkgateway

// Historical payloads used only as test fixtures, never as a runtime allowlist.
func VerifiedClientFingerprint() ClientFingerprint {
	return ClientFingerprint{
		VersionName: "6.13.0", VersionCode: 4696, MetadataVersion: 31,
		Il2cppBuildID:  "4618a298c531e54fcff819fbf369619749e3b3c5",
		Il2cppSHA256:   "14d89ac076291a0457ad1ba1b622bc7e884070137db4b8bf37b99349f9d2e950",
		MetadataSHA256: "f7e4d9b58112d6d37db9cde11535ca0f6478d11d4ee5e95af94b3a5e0658804c",
	}
}

func verifiedClientFingerprints() []ClientFingerprint {
	return []ClientFingerprint{VerifiedClientFingerprint(), {
		VersionName: "6.13.5", VersionCode: 4712, MetadataVersion: 31,
		Il2cppBuildID:  "2e139ad5c76530ae02fa9a1e829ad3ee6d8baa98",
		Il2cppSHA256:   "de1bfd6f51d8e699e2ed5f3bf6a41a1aa32d994219a184f19036a2a26ac4d620",
		MetadataSHA256: "f49575acacd50d6c557f28212524ea108250aebcbfd87b827257fd0c7eb07a3b",
	}}
}
