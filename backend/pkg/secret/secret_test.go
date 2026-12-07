package secret

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

func TestLoadConfigKeyPrecedence(t *testing.T) {
	key := bytes.Repeat([]byte{0x11}, 32)
	t.Setenv(ConfigKeyEnv, hex.EncodeToString(key))
	got, src, err := LoadConfigKey()
	if err != nil {
		t.Fatal(err)
	}
	if src != "env" || !bytes.Equal(got, key) {
		t.Fatalf("env 注入未优先生效：source=%s len=%d", src, len(got))
	}
	// base64 形态同样接受。
	t.Setenv(ConfigKeyEnv, base64.StdEncoding.EncodeToString(key))
	if got, _, err := LoadConfigKey(); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("base64 密钥解析失败：%v", err)
	}
}

func TestLoadConfigKeyMissingFileFails(t *testing.T) {
	t.Setenv(ConfigKeyEnv, "")
	// 指向目录：既不是可读密钥文件，也无法生成——必须报错而不是静默给空密钥。
	t.Setenv(ConfigKeyFileEnv, t.TempDir())
	if _, _, err := LoadConfigKey(); err == nil {
		t.Fatal("密钥不可读时不应静默返回空密钥")
	}
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	t.Setenv(ConfigKeyEnv, hex.EncodeToString(bytes.Repeat([]byte{0x22}, 32)))
	enc, err := EncryptValue("tushare-token-abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncrypted(enc) || strings.Contains(enc, "tushare-token") {
		t.Fatalf("密文格式异常：%q", enc)
	}
	got, err := DecryptValue(enc)
	if err != nil || got != "tushare-token-abcdef" {
		t.Fatalf("解密失败：%q %v", got, err)
	}
	// 旧明文继续可读（向后兼容），不视为密文。
	legacy, err := DecryptValue("plain-legacy-token")
	if err != nil || legacy != "plain-legacy-token" || IsEncrypted("plain-legacy-token") {
		t.Fatal("旧明文兼容被破坏")
	}
}

func TestDecryptWithWrongKeyFails(t *testing.T) {
	keyA := bytes.Repeat([]byte{0x33}, 32)
	keyB := bytes.Repeat([]byte{0x44}, 32)
	raw, err := Encrypt(keyA, []byte("secret-value"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decrypt(keyB, raw); err == nil {
		t.Fatal("错误密钥不应解出明文")
	}
	if _, err := Decrypt(keyA, raw); err != nil {
		t.Fatalf("正确密钥解密失败：%v", err)
	}
}

func TestFingerprintStableAndShort(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	fp := Fingerprint(key)
	if len(fp) != 16 {
		t.Fatalf("指纹应为 16 位 hex，实际 %d", len(fp))
	}
	if fp != Fingerprint(key) {
		t.Fatal("同密钥指纹应稳定")
	}
}
