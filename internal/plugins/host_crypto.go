package plugins

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/md5"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	cryptoMaxRandomBytes          = 4096
	cryptoMinDeriveKeyLen         = 16
	cryptoMaxDeriveKeyLen         = 64
	cryptoDefaultDeriveKeyLen     = 32
	cryptoDefaultSaltBytes        = 16
	cryptoMaxSaltBytes            = 4096
	cryptoMaxInfoBytes            = 4096
	cryptoMaxSecretInputBytes     = 1 << 20        // 1 MiB
	cryptoMaxPlaintextBytes       = 16 << 20       // 16 MiB
	cryptoMaxAADBytes             = 64 << 10       // 64 KiB
	cryptoAES256KeyBytes          = 32
	cryptoGCMNonceBytes           = 12
	cryptoGCMTagBytes             = 16
	cryptoMinPBKDF2Iterations     = 10000
	cryptoMaxPBKDF2Iterations     = 600000
	cryptoDefaultPBKDF2Iterations = 210000
)

func (rt *Runtime) dispatchCryptoHostMethod(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "host.crypto.hash":
		return rt.cryptoHash(params)
	case "host.crypto.hmac":
		return rt.cryptoHMAC(params)
	case "host.crypto.random_bytes":
		return rt.cryptoRandomBytes(params)
	case "host.crypto.random_uuid":
		return rt.cryptoRandomUUID(params)
	case "host.crypto.derive_key":
		return rt.cryptoDeriveKey(params)
	case "host.crypto.encrypt":
		return rt.cryptoEncrypt(params)
	case "host.crypto.decrypt":
		return rt.cryptoDecrypt(params)
	default:
		return nil, rpcErr(-32601, "unknown host method: "+method)
	}
}

func newCryptoHash(alg string, allowMD5 bool) (hash.Hash, string, bool) {
	switch strings.ToLower(strings.TrimSpace(alg)) {
	case "sha1":
		return sha1.New(), "sha1", true
	case "sha256":
		return sha256.New(), "sha256", true
	case "sha512":
		return sha512.New(), "sha512", true
	case "md5":
		if !allowMD5 {
			return nil, "", false
		}
		return md5.New(), "md5", true
	default:
		return nil, "", false
	}
}

func (rt *Runtime) cryptoHash(params json.RawMessage) (any, *rpcError) {
	var p struct {
		Algorithm string  `json:"algorithm"`
		Text      *string `json:"text"`
		Base64    *string `json:"base64"`
		FilePath  *string `json:"file_path"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, rpcErr(-32602, "invalid host.crypto.hash params: "+err.Error())
	}
	h, alg, ok := newCryptoHash(p.Algorithm, true)
	if !ok {
		return nil, rpcErr(-32602, "algorithm must be one of sha1, sha256, sha512, md5")
	}

	inputs := 0
	if p.Text != nil {
		inputs++
	}
	if p.Base64 != nil {
		inputs++
	}
	if p.FilePath != nil {
		inputs++
	}
	if inputs != 1 {
		return nil, rpcErr(-32602, "host.crypto.hash requires exactly one of text, base64, or file_path")
	}

	var size int64
	switch {
	case p.FilePath != nil:
		f, _, root, _, rerr := rt.openFSReadFile(*p.FilePath)
		if rerr != nil {
			return nil, rerr
		}
		n, err := io.Copy(h, f)
		_ = f.Close()
		_ = root.Close()
		if err != nil {
			return nil, rpcErr(-32004, err.Error())
		}
		size = n
	case p.Base64 != nil:
		data, err := base64.StdEncoding.DecodeString(*p.Base64)
		if err != nil {
			return nil, rpcErr(-32602, "invalid base64 input: "+err.Error())
		}
		_, _ = h.Write(data)
		size = int64(len(data))
	case p.Text != nil:
		data := []byte(*p.Text)
		_, _ = h.Write(data)
		size = int64(len(data))
	}

	sum := h.Sum(nil)
	return map[string]any{
		"algorithm": alg,
		"hex":       hex.EncodeToString(sum),
		"base64":    base64.StdEncoding.EncodeToString(sum),
		"size":      size,
	}, nil
}

func (rt *Runtime) cryptoHMAC(params json.RawMessage) (any, *rpcError) {
	var p struct {
		Algorithm  string  `json:"algorithm"`
		KeyText    *string `json:"key_text"`
		KeyBase64  *string `json:"key_base64"`
		DataText   *string `json:"data_text"`
		DataBase64 *string `json:"data_base64"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, rpcErr(-32602, "invalid host.crypto.hmac params: "+err.Error())
	}
	algNorm := strings.ToLower(strings.TrimSpace(p.Algorithm))
	var hashFn func() hash.Hash
	switch algNorm {
	case "sha1":
		hashFn = sha1.New
	case "sha256":
		hashFn = sha256.New
	case "sha512":
		hashFn = sha512.New
	default:
		return nil, rpcErr(-32602, "algorithm must be one of sha1, sha256, sha512")
	}

	if (p.KeyText == nil) == (p.KeyBase64 == nil) {
		return nil, rpcErr(-32602, "host.crypto.hmac requires exactly one of key_text or key_base64")
	}
	if (p.DataText == nil) == (p.DataBase64 == nil) {
		return nil, rpcErr(-32602, "host.crypto.hmac requires exactly one of data_text or data_base64")
	}

	var key []byte
	if p.KeyBase64 != nil {
		decoded, err := base64.StdEncoding.DecodeString(*p.KeyBase64)
		if err != nil {
			return nil, rpcErr(-32602, "invalid key_base64: "+err.Error())
		}
		key = decoded
	} else {
		key = []byte(*p.KeyText)
	}

	var data []byte
	if p.DataBase64 != nil {
		decoded, err := base64.StdEncoding.DecodeString(*p.DataBase64)
		if err != nil {
			return nil, rpcErr(-32602, "invalid data_base64: "+err.Error())
		}
		data = decoded
	} else {
		data = []byte(*p.DataText)
	}

	mac := hmac.New(hashFn, key)
	_, _ = mac.Write(data)
	sum := mac.Sum(nil)
	return map[string]any{
		"algorithm": algNorm,
		"hex":       hex.EncodeToString(sum),
		"base64":    base64.StdEncoding.EncodeToString(sum),
	}, nil
}

func decodeStrictCryptoParams(params json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("unexpected trailing JSON data")
	}
	return nil
}

func decodeCryptoBase64(field, raw string, maxBytes int) ([]byte, *rpcError) {
	if maxBytes > 0 && base64.StdEncoding.DecodedLen(len(raw)) > maxBytes+4 {
		return nil, rpcErr(-32602, fmt.Sprintf("%s exceeds maximum size (%d bytes)", field, maxBytes))
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, rpcErr(-32602, fmt.Sprintf("invalid %s: %v", field, err))
	}
	if maxBytes > 0 && len(b) > maxBytes {
		return nil, rpcErr(-32602, fmt.Sprintf("%s exceeds maximum size (%d bytes)", field, maxBytes))
	}
	return b, nil
}

func decodeCryptoOptionalAAD(aadText, aadBase64 *string) ([]byte, *rpcError) {
	if aadText != nil && aadBase64 != nil {
		return nil, rpcErr(-32602, "provide at most one of aad_text or aad_base64")
	}
	if aadText != nil {
		if len(*aadText) > cryptoMaxAADBytes {
			return nil, rpcErr(-32602, fmt.Sprintf("aad_text exceeds maximum size (%d bytes)", cryptoMaxAADBytes))
		}
		return []byte(*aadText), nil
	}
	if aadBase64 != nil {
		return decodeCryptoBase64("aad_base64", *aadBase64, cryptoMaxAADBytes)
	}
	return nil, nil
}

func (rt *Runtime) cryptoRandomBytes(params json.RawMessage) (any, *rpcError) {
	var p struct {
		Length int `json:"length"`
	}
	if err := decodeStrictCryptoParams(params, &p); err != nil {
		return nil, rpcErr(-32602, "invalid host.crypto.random_bytes params: "+err.Error())
	}
	if p.Length < 1 || p.Length > cryptoMaxRandomBytes {
		return nil, rpcErr(-32602, fmt.Sprintf("length must be between 1 and %d", cryptoMaxRandomBytes))
	}
	buf := make([]byte, p.Length)
	if _, err := rand.Read(buf); err != nil {
		return nil, rpcErr(-32004, "random generation failed: "+err.Error())
	}
	res := map[string]any{
		"base64": base64.StdEncoding.EncodeToString(buf),
		"hex":    hex.EncodeToString(buf),
		"length": p.Length,
	}
	clear(buf)
	return res, nil
}

func (rt *Runtime) cryptoRandomUUID(params json.RawMessage) (any, *rpcError) {
	var p struct{}
	if err := decodeStrictCryptoParams(params, &p); err != nil {
		return nil, rpcErr(-32602, "invalid host.crypto.random_uuid params: "+err.Error())
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, rpcErr(-32004, "random generation failed: "+err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40 // RFC 4122 version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant 10xx
	uuid := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	return map[string]any{
		"uuid": uuid,
	}, nil
}

func (rt *Runtime) cryptoDeriveKey(params json.RawMessage) (any, *rpcError) {
	var p struct {
		Algorithm  string  `json:"algorithm"`
		Password   *string `json:"password"`
		KeyText    *string `json:"key_text"`
		KeyBase64  *string `json:"key_base64"`
		SaltBase64 *string `json:"salt_base64"`
		InfoText   *string `json:"info_text"`
		InfoBase64 *string `json:"info_base64"`
		Iterations *int    `json:"iterations"`
		Length     *int    `json:"length"`
	}
	if err := decodeStrictCryptoParams(params, &p); err != nil {
		return nil, rpcErr(-32602, "invalid host.crypto.derive_key params: "+err.Error())
	}
	alg := strings.ToLower(strings.TrimSpace(p.Algorithm))
	if alg != "pbkdf2-sha256" && alg != "hkdf-sha256" {
		return nil, rpcErr(-32602, "algorithm must be pbkdf2-sha256 or hkdf-sha256")
	}

	secretCount := 0
	if p.Password != nil {
		secretCount++
	}
	if p.KeyText != nil {
		secretCount++
	}
	if p.KeyBase64 != nil {
		secretCount++
	}
	if secretCount != 1 {
		return nil, rpcErr(-32602, "host.crypto.derive_key requires exactly one of password, key_text, or key_base64")
	}

	var secret []byte
	switch {
	case p.Password != nil:
		if len(*p.Password) > cryptoMaxSecretInputBytes {
			return nil, rpcErr(-32602, fmt.Sprintf("password exceeds maximum size (%d bytes)", cryptoMaxSecretInputBytes))
		}
		secret = []byte(*p.Password)
	case p.KeyText != nil:
		if len(*p.KeyText) > cryptoMaxSecretInputBytes {
			return nil, rpcErr(-32602, fmt.Sprintf("key_text exceeds maximum size (%d bytes)", cryptoMaxSecretInputBytes))
		}
		secret = []byte(*p.KeyText)
	case p.KeyBase64 != nil:
		decoded, rerr := decodeCryptoBase64("key_base64", *p.KeyBase64, cryptoMaxSecretInputBytes)
		if rerr != nil {
			return nil, rerr
		}
		secret = decoded
	}
	defer clear(secret)

	keyLen := cryptoDefaultDeriveKeyLen
	if p.Length != nil {
		keyLen = *p.Length
	}
	if keyLen < cryptoMinDeriveKeyLen || keyLen > cryptoMaxDeriveKeyLen {
		return nil, rpcErr(-32602, fmt.Sprintf("length must be between %d and %d", cryptoMinDeriveKeyLen, cryptoMaxDeriveKeyLen))
	}

	var salt []byte
	if p.SaltBase64 == nil {
		salt = make([]byte, cryptoDefaultSaltBytes)
		if _, err := rand.Read(salt); err != nil {
			return nil, rpcErr(-32004, "salt generation failed: "+err.Error())
		}
	} else {
		decoded, rerr := decodeCryptoBase64("salt_base64", *p.SaltBase64, cryptoMaxSaltBytes)
		if rerr != nil {
			return nil, rerr
		}
		if alg == "pbkdf2-sha256" && len(decoded) == 0 {
			return nil, rpcErr(-32602, "salt_base64 must not be empty for pbkdf2-sha256")
		}
		salt = decoded
	}

	if p.InfoText != nil && p.InfoBase64 != nil {
		return nil, rpcErr(-32602, "provide at most one of info_text or info_base64")
	}

	var (
		derived    []byte
		iterations int
		err        error
	)
	switch alg {
	case "pbkdf2-sha256":
		if p.InfoText != nil || p.InfoBase64 != nil {
			return nil, rpcErr(-32602, "info_text and info_base64 are only valid for hkdf-sha256")
		}
		iterations = cryptoDefaultPBKDF2Iterations
		if p.Iterations != nil {
			iterations = *p.Iterations
		}
		if iterations < cryptoMinPBKDF2Iterations || iterations > cryptoMaxPBKDF2Iterations {
			return nil, rpcErr(-32602, fmt.Sprintf("iterations must be between %d and %d", cryptoMinPBKDF2Iterations, cryptoMaxPBKDF2Iterations))
		}
		derived, err = pbkdf2.Key(sha256.New, string(secret), salt, iterations, keyLen)
	case "hkdf-sha256":
		if p.Iterations != nil {
			return nil, rpcErr(-32602, "iterations is only valid for pbkdf2-sha256")
		}
		var info []byte
		if p.InfoText != nil {
			if len(*p.InfoText) > cryptoMaxInfoBytes {
				return nil, rpcErr(-32602, fmt.Sprintf("info_text exceeds maximum size (%d bytes)", cryptoMaxInfoBytes))
			}
			info = []byte(*p.InfoText)
		} else if p.InfoBase64 != nil {
			decoded, rerr := decodeCryptoBase64("info_base64", *p.InfoBase64, cryptoMaxInfoBytes)
			if rerr != nil {
				return nil, rerr
			}
			info = decoded
		}
		derived, err = hkdf.Key(sha256.New, secret, salt, string(info), keyLen)
	}
	if err != nil {
		return nil, rpcErr(-32004, "key derivation failed: "+err.Error())
	}
	defer clear(derived)

	res := map[string]any{
		"algorithm":   alg,
		"key_base64":  base64.StdEncoding.EncodeToString(derived),
		"key_hex":     hex.EncodeToString(derived),
		"salt_base64": base64.StdEncoding.EncodeToString(salt),
		"length":      keyLen,
	}
	if alg == "pbkdf2-sha256" {
		res["iterations"] = iterations
	}
	return res, nil
}

func (rt *Runtime) cryptoEncrypt(params json.RawMessage) (any, *rpcError) {
	var p struct {
		Algorithm       string  `json:"algorithm"`
		PlaintextText   *string `json:"plaintext_text"`
		PlaintextBase64 *string `json:"plaintext_base64"`
		KeyBase64       *string `json:"key_base64"`
		Password        *string `json:"password"`
		Iterations      *int    `json:"iterations"`
		AADText         *string `json:"aad_text"`
		AADBase64       *string `json:"aad_base64"`
	}
	if err := decodeStrictCryptoParams(params, &p); err != nil {
		msg := err.Error()
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "unknown field") && (strings.Contains(lower, "nonce") || strings.Contains(lower, "\"iv\"")) {
			return nil, rpcErr(-32602, "host.crypto.encrypt does not accept caller-supplied nonce; host always generates a fresh 12-byte random nonce")
		}
		return nil, rpcErr(-32602, "invalid host.crypto.encrypt params: "+msg)
	}
	alg := strings.ToLower(strings.TrimSpace(p.Algorithm))
	if alg == "" {
		alg = "aes-256-gcm"
	}
	if alg != "aes-256-gcm" {
		return nil, rpcErr(-32602, "only aes-256-gcm is supported")
	}

	if (p.PlaintextText == nil) == (p.PlaintextBase64 == nil) {
		return nil, rpcErr(-32602, "host.crypto.encrypt requires exactly one of plaintext_text or plaintext_base64")
	}
	var plaintext []byte
	if p.PlaintextText != nil {
		if len(*p.PlaintextText) > cryptoMaxPlaintextBytes {
			return nil, rpcErr(-32602, fmt.Sprintf("plaintext_text exceeds maximum size (%d bytes)", cryptoMaxPlaintextBytes))
		}
		plaintext = []byte(*p.PlaintextText)
	} else {
		decoded, rerr := decodeCryptoBase64("plaintext_base64", *p.PlaintextBase64, cryptoMaxPlaintextBytes)
		if rerr != nil {
			return nil, rerr
		}
		plaintext = decoded
	}

	if (p.KeyBase64 == nil) == (p.Password == nil) {
		return nil, rpcErr(-32602, "host.crypto.encrypt requires exactly one of key_base64 or password")
	}
	var (
		key          []byte
		salt         []byte
		iterations   int
		usedPassword bool
	)
	if p.KeyBase64 != nil {
		if p.Iterations != nil {
			return nil, rpcErr(-32602, "iterations is only valid with password")
		}
		decoded, rerr := decodeCryptoBase64("key_base64", *p.KeyBase64, cryptoAES256KeyBytes)
		if rerr != nil {
			return nil, rerr
		}
		if len(decoded) != cryptoAES256KeyBytes {
			return nil, rpcErr(-32602, fmt.Sprintf("key_base64 must decode to exactly %d bytes for aes-256-gcm", cryptoAES256KeyBytes))
		}
		key = decoded
	} else {
		if *p.Password == "" {
			return nil, rpcErr(-32602, "password must not be empty")
		}
		if len(*p.Password) > cryptoMaxSecretInputBytes {
			return nil, rpcErr(-32602, fmt.Sprintf("password exceeds maximum size (%d bytes)", cryptoMaxSecretInputBytes))
		}
		iterations = cryptoDefaultPBKDF2Iterations
		if p.Iterations != nil {
			iterations = *p.Iterations
		}
		if iterations < cryptoMinPBKDF2Iterations || iterations > cryptoMaxPBKDF2Iterations {
			return nil, rpcErr(-32602, fmt.Sprintf("iterations must be between %d and %d", cryptoMinPBKDF2Iterations, cryptoMaxPBKDF2Iterations))
		}
		salt = make([]byte, cryptoDefaultSaltBytes)
		if _, err := rand.Read(salt); err != nil {
			return nil, rpcErr(-32004, "salt generation failed: "+err.Error())
		}
		derived, err := pbkdf2.Key(sha256.New, *p.Password, salt, iterations, cryptoAES256KeyBytes)
		if err != nil {
			return nil, rpcErr(-32004, "key derivation failed: "+err.Error())
		}
		key = derived
		usedPassword = true
	}
	defer clear(key)

	aad, rerr := decodeCryptoOptionalAAD(p.AADText, p.AADBase64)
	if rerr != nil {
		return nil, rerr
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, rpcErr(-32004, "cipher initialization failed: "+err.Error())
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, rpcErr(-32004, "gcm initialization failed: "+err.Error())
	}
	nonce := make([]byte, cryptoGCMNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, rpcErr(-32004, "nonce generation failed: "+err.Error())
	}
	ciphertext := aead.Seal(nil, nonce, plaintext, aad)

	res := map[string]any{
		"algorithm":         "aes-256-gcm",
		"ciphertext_base64": base64.StdEncoding.EncodeToString(ciphertext),
		"nonce_base64":      base64.StdEncoding.EncodeToString(nonce),
	}
	if usedPassword {
		res["kdf"] = "pbkdf2-sha256"
		res["salt_base64"] = base64.StdEncoding.EncodeToString(salt)
		res["iterations"] = iterations
	}
	return res, nil
}

func (rt *Runtime) cryptoDecrypt(params json.RawMessage) (any, *rpcError) {
	var p struct {
		Algorithm        string  `json:"algorithm"`
		CiphertextBase64 *string `json:"ciphertext_base64"`
		NonceBase64      *string `json:"nonce_base64"`
		KeyBase64        *string `json:"key_base64"`
		Password         *string `json:"password"`
		SaltBase64       *string `json:"salt_base64"`
		Iterations       *int    `json:"iterations"`
		AADText          *string `json:"aad_text"`
		AADBase64        *string `json:"aad_base64"`
	}
	if err := decodeStrictCryptoParams(params, &p); err != nil {
		return nil, rpcErr(-32602, "invalid host.crypto.decrypt params: "+err.Error())
	}
	alg := strings.ToLower(strings.TrimSpace(p.Algorithm))
	if alg == "" {
		alg = "aes-256-gcm"
	}
	if alg != "aes-256-gcm" {
		return nil, rpcErr(-32602, "only aes-256-gcm is supported")
	}

	if p.CiphertextBase64 == nil || strings.TrimSpace(*p.CiphertextBase64) == "" {
		return nil, rpcErr(-32602, "ciphertext_base64 is required")
	}
	ciphertext, rerr := decodeCryptoBase64("ciphertext_base64", *p.CiphertextBase64, cryptoMaxPlaintextBytes+cryptoGCMTagBytes)
	if rerr != nil {
		return nil, rerr
	}

	if p.NonceBase64 == nil || strings.TrimSpace(*p.NonceBase64) == "" {
		return nil, rpcErr(-32602, "nonce_base64 is required")
	}
	nonce, rerr := decodeCryptoBase64("nonce_base64", *p.NonceBase64, cryptoGCMNonceBytes)
	if rerr != nil {
		return nil, rerr
	}
	if len(nonce) != cryptoGCMNonceBytes {
		return nil, rpcErr(-32602, fmt.Sprintf("nonce_base64 must decode to exactly %d bytes", cryptoGCMNonceBytes))
	}

	if (p.KeyBase64 == nil) == (p.Password == nil) {
		return nil, rpcErr(-32602, "host.crypto.decrypt requires exactly one of key_base64 or password")
	}
	var key []byte
	if p.KeyBase64 != nil {
		if p.SaltBase64 != nil || p.Iterations != nil {
			return nil, rpcErr(-32602, "salt_base64 and iterations are only valid with password")
		}
		decoded, rerr := decodeCryptoBase64("key_base64", *p.KeyBase64, cryptoAES256KeyBytes)
		if rerr != nil {
			return nil, rerr
		}
		if len(decoded) != cryptoAES256KeyBytes {
			return nil, rpcErr(-32602, fmt.Sprintf("key_base64 must decode to exactly %d bytes for aes-256-gcm", cryptoAES256KeyBytes))
		}
		key = decoded
	} else {
		if *p.Password == "" {
			return nil, rpcErr(-32602, "password must not be empty")
		}
		if len(*p.Password) > cryptoMaxSecretInputBytes {
			return nil, rpcErr(-32602, fmt.Sprintf("password exceeds maximum size (%d bytes)", cryptoMaxSecretInputBytes))
		}
		if p.SaltBase64 == nil || strings.TrimSpace(*p.SaltBase64) == "" {
			return nil, rpcErr(-32602, "salt_base64 is required with password")
		}
		salt, rerr := decodeCryptoBase64("salt_base64", *p.SaltBase64, cryptoMaxSaltBytes)
		if rerr != nil {
			return nil, rerr
		}
		if len(salt) == 0 {
			return nil, rpcErr(-32602, "salt_base64 must not be empty")
		}
		if p.Iterations == nil {
			return nil, rpcErr(-32602, "iterations is required with password")
		}
		if *p.Iterations < cryptoMinPBKDF2Iterations || *p.Iterations > cryptoMaxPBKDF2Iterations {
			return nil, rpcErr(-32602, fmt.Sprintf("iterations must be between %d and %d", cryptoMinPBKDF2Iterations, cryptoMaxPBKDF2Iterations))
		}
		derived, err := pbkdf2.Key(sha256.New, *p.Password, salt, *p.Iterations, cryptoAES256KeyBytes)
		if err != nil {
			return nil, rpcErr(-32004, "key derivation failed: "+err.Error())
		}
		key = derived
	}
	defer clear(key)

	aad, rerr := decodeCryptoOptionalAAD(p.AADText, p.AADBase64)
	if rerr != nil {
		return nil, rerr
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, rpcErr(-32004, "cipher initialization failed: "+err.Error())
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, rpcErr(-32004, "gcm initialization failed: "+err.Error())
	}
	if len(ciphertext) < aead.Overhead() {
		return nil, rpcErr(-32004, "decryption failed: authentication failed")
	}
	plaintext, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, rpcErr(-32004, "decryption failed: authentication failed")
	}

	isUTF8 := utf8.Valid(plaintext)
	res := map[string]any{
		"plaintext_base64": base64.StdEncoding.EncodeToString(plaintext),
		"is_utf8":          isUTF8,
	}
	if isUTF8 {
		res["plaintext_text"] = string(plaintext)
	}
	return res, nil
}
