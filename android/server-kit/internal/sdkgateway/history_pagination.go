package sdkgateway

import (
	"net/http"
	"strconv"
)

// Android copies this complete pair into OAuth as well as the signed URL.
// Accept that shape only on the authenticated history read, with exact values.
func matchingHistoryPagination(r *http.Request, values map[string]string) bool {
	if r.Method != http.MethodGet || r.URL.Path != "/v1.0/payment/history" && r.URL.Path != "/v1.0/payment/subscription/history" {
		return false
	}
	query := r.URL.Query()
	if len(query) != 2 || len(query["offset"]) != 1 || len(query["limit"]) != 1 {
		return false
	}
	for _, name := range []string{"offset", "limit"} {
		raw := query.Get(name)
		n, err := strconv.ParseUint(raw, 10, 31)
		if err != nil || strconv.FormatUint(n, 10) != raw || values[name] != raw {
			return false
		}
		if name == "limit" && (n < 1 || n > 100) {
			return false
		}
	}
	return true
}
