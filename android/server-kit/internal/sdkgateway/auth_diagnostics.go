package sdkgateway

import "errors"

// Authentication diagnostics are a finite local-observer vocabulary. Never
// include an input value, parser error, registry identity or signing material.
type authFailureCode string

const (
	authHeaderCountInvalid          authFailureCode = "auth-header-count-invalid"
	authOAuthHeaderInvalid          authFailureCode = "auth-oauth-header-invalid"
	authOAuthParameterCountInvalid  authFailureCode = "auth-oauth-parameter-count-invalid"
	authOAuthQuotedParameterInvalid authFailureCode = "auth-oauth-quoted-parameter-invalid"
	authOAuthDuplicateParameter     authFailureCode = "auth-oauth-duplicate-parameter"
	authOAuthEncodingInvalid        authFailureCode = "auth-oauth-encoding-invalid"
	authOAuthValueInvalid           authFailureCode = "auth-oauth-value-invalid"
	authParameterSetInvalid         authFailureCode = "auth-parameter-set-invalid"
	authRequiredParameterMissing    authFailureCode = "auth-required-parameter-missing"
	authVersionInvalid              authFailureCode = "auth-version-invalid"
	authConsumerMismatch            authFailureCode = "auth-consumer-mismatch"
	authNonceInvalid                authFailureCode = "auth-nonce-invalid"
	authBodyHashMismatch            authFailureCode = "auth-body-hash-mismatch"
	authTimestampInvalid            authFailureCode = "auth-timestamp-invalid"
	authTimestampOutsideWindow      authFailureCode = "auth-timestamp-outside-window"
	authSignatureEncodingInvalid    authFailureCode = "auth-signature-encoding-invalid"
	authAlgorithmRejected           authFailureCode = "auth-algorithm-rejected"
	authSignatureContextInvalid     authFailureCode = "auth-signature-context-invalid"
	authHMACSignatureMismatch       authFailureCode = "auth-hmac-signature-mismatch"
	authRequestorUnknown            authFailureCode = "auth-requestor-unknown"
	authRegistryKeyInvalid          authFailureCode = "auth-registry-key-invalid"
	authASHashEncodingInvalid       authFailureCode = "auth-as-hash-encoding-invalid"
	authASHashMismatch              authFailureCode = "auth-as-hash-mismatch"
	authRSASignatureMismatch        authFailureCode = "auth-rsa-signature-mismatch"
)

type authenticationRejection struct {
	code      authFailureCode
	algorithm string
}

// Error remains generic so even accidental error logging exposes no input.
func (*authenticationRejection) Error() string { return "invalid SDK authentication" }

func rejectAuthentication(code authFailureCode, algorithm string) error {
	return &authenticationRejection{code: code, algorithm: validatedSignatureAlgorithm(algorithm)}
}

func validatedSignatureAlgorithm(value string) string {
	switch value {
	case "HMAC-SHA1", "RSA-SHA1":
		return value
	default:
		return ""
	}
}

func authenticationFailureMetadata(err error) (reason, algorithm string) {
	var rejection *authenticationRejection
	if errors.As(err, &rejection) && rejection != nil {
		switch rejection.code {
		case authHeaderCountInvalid, authOAuthHeaderInvalid, authOAuthParameterCountInvalid,
			authOAuthQuotedParameterInvalid, authOAuthDuplicateParameter, authOAuthEncodingInvalid,
			authOAuthValueInvalid, authParameterSetInvalid, authRequiredParameterMissing,
			authVersionInvalid, authConsumerMismatch, authNonceInvalid, authBodyHashMismatch,
			authTimestampInvalid, authTimestampOutsideWindow, authSignatureEncodingInvalid,
			authAlgorithmRejected, authSignatureContextInvalid, authHMACSignatureMismatch,
			authRequestorUnknown, authRegistryKeyInvalid, authASHashEncodingInvalid,
			authASHashMismatch, authRSASignatureMismatch:
			return string(rejection.code), validatedSignatureAlgorithm(rejection.algorithm)
		}
	}
	return "signature-or-identity-rejected", ""
}
