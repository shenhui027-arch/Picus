package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"sort"
	"strings"
)

// rid returns prefix plus n random bytes in hex.
func rid(prefix string, n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// pkcs7 pads to a multiple of block (the WeCom scheme uses 32, which is still a multiple of the AES block).
func pkcs7(b []byte, block int) []byte {
	n := block - len(b)%block
	out := make([]byte, 0, len(b)+n)
	out = append(out, b...)
	return append(out, bytes.Repeat([]byte{byte(n)}, n)...)
}

func cbcEncrypt(key, iv, padded []byte) []byte {
	blk, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(out, padded)
	return out
}

// feishuEncrypt builds the Encrypt Key body: base64(iv || AES-256-CBC(sha256(key), pkcs7(plain))).
func feishuEncrypt(encryptKey string, plain []byte) string {
	sum := sha256.Sum256([]byte(encryptKey))
	iv := make([]byte, 16)
	_, _ = rand.Read(iv)
	ct := cbcEncrypt(sum[:], iv, pkcs7(plain, 16))
	return base64.StdEncoding.EncodeToString(append(iv, ct...))
}

// feishuSig is sha256(timestamp + nonce + encryptKey + body) in lower hex.
func feishuSig(ts, nonce, key string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(ts))
	h.Write([]byte(nonce))
	h.Write([]byte(key))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// wecomEncrypt builds the callback ciphertext: random(16) | len(4, big endian) | msg | receiveid, padded to 32.
func wecomEncrypt(aesKey, receiveID string, msg []byte) (string, error) {
	key, err := base64.StdEncoding.DecodeString(aesKey + "=")
	if err != nil {
		return "", err
	}
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(msg)))
	buf = append(buf, l[:]...)
	buf = append(buf, msg...)
	buf = append(buf, receiveID...)
	ct := cbcEncrypt(key, key[:16], pkcs7(buf, 32))
	return base64.StdEncoding.EncodeToString(ct), nil
}

// wecomSig is sha1 over the lexicographically sorted token, timestamp, nonce and ciphertext.
func wecomSig(token, ts, nonce, enc string) string {
	parts := []string{token, ts, nonce, enc}
	sort.Strings(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	return hex.EncodeToString(sum[:])
}

// dingSign is base64(HMAC-SHA256(key=secret, timestamp + "\n" + secret)).
func dingSign(ts, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}
