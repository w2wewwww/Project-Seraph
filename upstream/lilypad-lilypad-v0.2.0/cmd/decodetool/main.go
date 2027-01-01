package main

// 解码 lilypad 二进制响应：从 stdin 读 base64 body，输出明文 JSON
import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"lilypad/internal/codec"
)

func main() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read stdin:", err)
		os.Exit(1)
	}
	body, err := base64.StdEncoding.DecodeString(trimSpace(string(raw)))
	if err != nil {
		fmt.Fprintln(os.Stderr, "base64:", err)
		os.Exit(1)
	}
	m, err := codec.Decode(body)
	if err != nil {
		fmt.Fprintln(os.Stderr, "decode:", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(m, "", "  ")
	fmt.Println(string(out))
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\n' || s[start] == '\r' || s[start] == '\t') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\n' || s[end-1] == '\r' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}
