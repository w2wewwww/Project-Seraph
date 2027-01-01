# Independent response-signature test material

The existing game reply scheme signs the final chained-XOR(gzip(JSON)) wire
body using RSA / PKCS#1 v1.5 / SHA-1. Preserve that verifier and replace only
its confirmed game-server public key with the matching isolated service key.
Platform SDK authentication is a separate interface and must retain its own
verified request schema and keys.

The PC-only preparation tool creates a new RSA-2048 test identity and a private
preview configuration for an existing isolated instance:

```text
python tools/prepare_signature_test.py --instance <isolated-instance> --output <external-public-materials> --lilypad-source <current-source> --go <go-1.26.6-executable> --go-cache <external-go-cache> --go-mod-cache <external-module-cache>
```

Use `--key-filename <private-basename>` to create a separate test key when
rotating an identity; the value is restricted to a single filename inside the
instance's private directory.

It preserves the running configuration and starts no service. The private key
stays in the instance's private directory; the preview YAML points to that key
file, matching Lilypad's runtime file-loading behavior.
The external material directory contains only public keys, synthetic test replies,
verification results and the staged helper/source used to check them. No original
game account, resource, SDK token or live response is used in these fixtures.

Public exports provide SPKI PEM/DER, PKCS#1 RSAPublicKey DER, pure Base64 PKCS#1
text and RSAParameters Modulus/Exponent Base64. Digests distinguish all formats;
the Base64 text file has one final LF. Choose the actual Android import format
only after inspecting the current method and validating its runtime behavior.
The RSA-2048 server check does not prove that a particular client import path
accepts that key size.

Four fixtures each include `wire.bin`, `x-signature.txt`, `public.pem` and decoded
synthetic JSON. The valid reply must verify. A changed body, changed signature,
and different public key must fail. The body-change fixture remains valid gzip
and JSON, so its rejection specifically checks the signed wire bytes. Actual
current Lilypad config, codec and signer source is staged in an isolated helper
without a listener/database; an independent Python crypto implementation repeats
the positive/negative signature checks.

The manifest records source fingerprints and explicitly leaves actual Android
public-key import and reply verification unconfirmed. The default health-test
instance uses noop signing until a reviewed matching private configuration is
selected. Switching that configuration, transferring the identity into Termux's
private data and validating Android authorization/login remain separate actions.
