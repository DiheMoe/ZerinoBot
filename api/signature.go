package api

import (
	"crypto/ed25519"
	"encoding/hex"
)

// VerifySignature 验证 webhook 请求的 Ed25519 签名（timestamp 为 X-Signature-Timestamp，signature 为 X-Signature-Ed25519）。
// 调用方需自行校验 timestamp 防重放，secret 为空时总是返回 false。
func (c *Client) VerifySignature(timestamp string, body []byte, signature string) bool {
	key := c.secrets().verifyKey
	var sig [ed25519.SignatureSize]byte
	if key == nil || len(signature) != hex.EncodedLen(len(sig)) {
		return false
	}
	if _, err := hex.Decode(sig[:], []byte(signature)); err != nil {
		return false
	}
	return ed25519.Verify(key, signedMessage(timestamp, body), sig[:])
}

// Sign 使用 Client 的 secret 对 timestamp 与 body 计算十六进制 Ed25519 签名，secret 为空时 panic。
func (c *Client) Sign(timestamp string, body []byte) string {
	key := c.secrets().signKey
	if key == nil {
		panic("api: sign with an empty secret")
	}
	return hex.EncodeToString(ed25519.Sign(key, signedMessage(timestamp, body)))
}

// 平台规则：循环拼接 secret 至不少于 32 字节，取前 32 字节作 Ed25519 种子。
func callbackKeys(secret string) (ed25519.PrivateKey, ed25519.PublicKey) {
	if secret == "" {
		return nil, nil
	}
	seed := secret
	for len(seed) < ed25519.SeedSize {
		seed += seed
	}
	priv := ed25519.NewKeyFromSeed([]byte(seed[:ed25519.SeedSize]))
	return priv, priv.Public().(ed25519.PublicKey)
}

func signedMessage(timestamp string, body []byte) []byte {
	msg := make([]byte, 0, len(timestamp)+len(body))
	msg = append(msg, timestamp...)
	return append(msg, body...)
}
