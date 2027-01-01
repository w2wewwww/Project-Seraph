package adminbridge

const maintenancePath = "/api/android/bootstrap/maintenance"

// Public state for the independent test instance. No account, pass identifier,
// source maintenance state, credential or SDK response is included.
const maintenanceJSON = `{"enabled":false,"start":0,"end":0,"region":"","cause":[],"pass":[],"pass_versions":[],"target_platforms":[]}`

// The pinned Android 6.13.0 Prologue callback decodes DownloadHandler.data by
// XORing each byte with the low byte of this uint32 LCG before JSON parsing.
// This is transport encoding for a public resource, separate from game RSA
// verification and SDK OAuth/HMAC authentication, which remain active.
var maintenanceWire = encodeMaintenance([]byte(maintenanceJSON))

func encodeMaintenance(input []byte) []byte {
	output := make([]byte, len(input))
	var state uint32
	for index, value := range input {
		state = state*0x015a4e35 + 1
		output[index] = value ^ byte(state)
	}
	return output
}
