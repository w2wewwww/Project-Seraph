package sdkgateway

import (
	"encoding/json"
	"errors"
	"strconv"
)

const androidPurchaseUnavailableBody = `{"result":"NG","code":17220,"message":"Client Internal Error"}` + "\n"

var paymentProductKeys = map[string]bool{
	"product_id": true, "productId": true, "country_code": true, "currency_code": true,
	"translated_name": true, "formatted_price": true, "price": true,
}

var paymentOrderKeys = map[string]bool{
	"orderId": true, "packageName": true, "productId": true, "purchaseTime": true,
	"purchaseState": true, "developerPayload": true, "signature": true,
	"obfuscatedAccountId": true, "purchaseToken": true, "userId": true,
	"receipt": true, "originalJson": true,
	"purchase_id": true, "product_id": true,
	"purchase_token": true, "purchase_time": true, "transaction_id": true,
	"transaction_date": true, "purchase_status": true, "xuid": true, "user_id": true,
}

func isPaymentPost(path string) bool {
	switch path {
	case "/v1.0/payment/purchase", "/v1.0/payment/purchase/commit",
		"/v1.0/payment/subscription/purchase", "/v1.0/payment/subscription/purchase/commit",
		"/v1.0/payment/purchase/alert", "/v1.0/payment/purchase/alert/setting/update":
		return true
	default:
		return false
	}
}

func isPurchasePath(path string) bool {
	switch path {
	case "/v1.0/payment/purchase", "/v1.0/payment/subscription/purchase":
		return true
	default:
		return false
	}
}

func isPurchaseCommitPath(path string) bool {
	switch path {
	case "/v1.0/payment/purchase/commit", "/v1.0/payment/subscription/purchase/commit":
		return true
	default:
		return false
	}
}

func validatePurchaseOrderResponse(requestBody []byte, output map[string]json.RawMessage) error {
	var request map[string]json.RawMessage
	if strictJSON(requestBody, &request, false) != nil {
		return errors.New("invalid purchase request body")
	}
	var requestedProductID string
	for _, key := range []string{"product_id", "productId"} {
		if value := request[key]; len(value) != 0 {
			var productID string
			if json.Unmarshal(value, &productID) != nil || productID == "" {
				return errors.New("invalid requested product identifier")
			}
			if requestedProductID != "" && requestedProductID != productID {
				return errors.New("conflicting requested product identifiers")
			}
			requestedProductID = productID
		}
	}
	var productID string
	if json.Unmarshal(output["product_id"], &productID) != nil || productID != requestedProductID {
		return errors.New("order product does not match request")
	}
	var entry struct {
		PurchaseID  string `json:"purchase_id"`
		NeedCaution *bool  `json:"need_caution_for_minors"`
	}
	if strictJSON(output["entry"], &entry, false) != nil || !printableASCII(entry.PurchaseID, 1, 256) || entry.NeedCaution == nil || *entry.NeedCaution {
		return errors.New("invalid local purchase order")
	}
	return nil
}

// validatePaymentRequest accepts only the SDK's known product/order fields.
// Account identity always comes from the signed requestor; legacy userId/xuid
// hints are discarded before forwarding. Sensitive receipt fields are neither
// logged nor copied into gateway observer events.
func validatePaymentRequest(path string, body []byte) ([]byte, error) {
	if path == "/v1.0/payment/purchase/alert/setting/update" {
		var setting struct {
			PurchaseAlert   *bool  `json:"purchase_alert"`
			ThresholdAmount *int64 `json:"threshold_amount"`
		}
		if strictJSON(body, &setting, true) != nil || setting.PurchaseAlert == nil || setting.ThresholdAmount == nil || *setting.ThresholdAmount < 0 || *setting.ThresholdAmount > 1_000_000_000 {
			return nil, errors.New("invalid alert setting")
		}
		return body, nil
	}
	var fields map[string]json.RawMessage
	if strictJSON(body, &fields, false) != nil || fields == nil || len(fields) == 0 || len(fields) > 32 {
		return nil, errors.New("invalid purchase object")
	}
	productSeen := false
	requestedProductID := ""
	credentialSeen := false
	for key, value := range fields {
		if paymentProductKeys[key] {
			if key == "product_id" || key == "productId" {
				var product string
				if json.Unmarshal(value, &product) != nil || !printableASCII(product, 1, 256) {
					return nil, errors.New("invalid product id")
				}
				if productSeen && requestedProductID != product {
					return nil, errors.New("conflicting product identifiers")
				}
				productSeen = true
				requestedProductID = product
			} else if key == "price" {
				var text string
				var number json.Number
				if json.Unmarshal(value, &text) != nil && json.Unmarshal(value, &number) != nil {
					return nil, errors.New("invalid price field")
				}
			} else {
				var text string
				if json.Unmarshal(value, &text) != nil || len(text) > 512 {
					return nil, errors.New("invalid product metadata")
				}
			}
			continue
		}
		if !paymentOrderKeys[key] {
			return nil, errors.New("unsupported purchase field")
		}
		if key == "userId" || key == "user_id" || key == "xuid" {
			var text string
			var number json.Number
			if json.Unmarshal(value, &text) != nil && json.Unmarshal(value, &number) != nil {
				return nil, errors.New("invalid client identity hint")
			}
			continue
		}
		if key == "purchaseToken" || key == "purchase_token" || key == "receipt" || key == "originalJson" || key == "signature" {
			var text string
			if json.Unmarshal(value, &text) != nil || len(text) > 48<<10 {
				return nil, errors.New("invalid purchase credential field")
			}
			credentialSeen = credentialSeen || text != ""
			continue
		}
		if key == "purchaseTime" || key == "purchaseState" || key == "purchase_time" || key == "purchase_status" {
			var integer int64
			if json.Unmarshal(value, &integer) != nil || integer < 0 {
				return nil, errors.New("invalid purchase integer field")
			}
			continue
		}
		var text string
		if json.Unmarshal(value, &text) != nil || len(text) > 4096 {
			return nil, errors.New("invalid purchase metadata")
		}
	}
	if !productSeen {
		return nil, errors.New("missing product id")
	}
	if isPurchasePath(path) && credentialSeen {
		return nil, errors.New("local purchase does not accept external store credentials")
	}
	if (path == "/v1.0/payment/purchase/commit" || path == "/v1.0/payment/subscription/purchase/commit") && !credentialSeen {
		return nil, errors.New("commit is missing purchase evidence")
	}
	// Do not let client-supplied account identity override the RSA requestor.
	delete(fields, "userId")
	delete(fields, "user_id")
	delete(fields, "xuid")
	clean, err := json.Marshal(fields)
	if err != nil {
		return nil, errors.New("cannot encode purchase object")
	}
	return clean, nil
}

func nonNegativeJSONNumber(value json.Number) bool {
	n, err := strconv.ParseFloat(value.String(), 64)
	return err == nil && n >= 0 && n < 1e15
}
