package api

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"
)

// 取自官方文档“回调地址验证”示例。
const (
	sampleAppID     = "11111111"
	sampleSecret    = "DG5g3B4j9X2KOErG"
	sampleTimestamp = "1725442341"
	sampleBody      = "Arq0D5A61EgUu4OxUvOp"
	sampleSignature = "87befc99c42c651b3aac0278e71ada338433ae26fcb24307bdc5ad38c1adc2d01bcfcadc0842edac85e85205028a1132afe09280305f13aa6909ffc2d652c706"
)

func signWithSeed(seed string) string {
	key := ed25519.NewKeyFromSeed([]byte(seed))
	return hex.EncodeToString(ed25519.Sign(key, []byte(sampleTimestamp+sampleBody)))
}

func TestSignature(t *testing.T) {
	tests := []struct {
		name   string
		secret string
		want   string
	}{
		{"official sample", sampleSecret, sampleSignature},
		{"secret shorter than 32 bytes", "0123456789", signWithSeed("01234567890123456789012345678901")},
		{"secret longer than 32 bytes", "0123456789abcdefghijklmnopqrstuvwxyz", signWithSeed("0123456789abcdefghijklmnopqrstuv")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewClient(sampleAppID, tt.secret)
			if got := c.Sign(sampleTimestamp, []byte(sampleBody)); got != tt.want {
				t.Errorf("Sign = %s, want %s", got, tt.want)
			}
			if !c.VerifySignature(sampleTimestamp, []byte(sampleBody), tt.want) {
				t.Error("VerifySignature rejected the signature")
			}
		})
	}
}

func TestVerifySignatureRejects(t *testing.T) {
	tests := []struct {
		name      string
		secret    string
		body      string
		signature string
	}{
		{"body changed after signing", sampleSecret, sampleBody + "x", sampleSignature},
		{"signature too long", sampleSecret, sampleBody, sampleSignature + "00"},
		{"signature not hex", sampleSecret, sampleBody, strings.Repeat("zz", ed25519.SignatureSize)},
		{"empty secret", "", sampleBody, signWithSeed(string(make([]byte, ed25519.SeedSize)))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewClient(sampleAppID, tt.secret)
			if c.VerifySignature(sampleTimestamp, []byte(tt.body), tt.signature) {
				t.Error("VerifySignature accepted the signature")
			}
		})
	}
}
