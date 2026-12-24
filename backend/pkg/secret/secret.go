package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 配置中心写穿加密（P1）：
//   - 落库值统一前缀 encv1:，密文 = base64(nonce‖ciphertext)；
//   - 主密钥默认取 secrets/appcfg.key（首启自动生成 32B），NT_CONFIG_KEY 手工注入优先；
//   - 旧明文值继续可读（无前缀原样返回），下次保存自动转密文；
//   - 解密失败只影响该键（按未配置处理），绝不清空或覆盖库内密文。
const (
	CipherPrefix = "encv1:"

	// ConfigKeyEnv 是主密钥的手工注入口（64 位 hex 或 base64 的 32 字节）。
	ConfigKeyEnv = "NT_CONFIG_KEY"
	// ConfigKeyFileEnv 覆盖密钥文件路径，默认 ./secrets/appcfg.key。
	ConfigKeyFileEnv = "NT_CONFIG_KEY_FILE"
	// DefaultConfigKeyFile 与应用容器内 /app/secrets 挂载一致。
	DefaultConfigKeyFile = "./secrets/appcfg.key"
)

var (
	cfgMu          sync.Mutex
	cfgKey         []byte
	cfgSource      string
	cfgFingerprint string
	decryptFails   atomic.Uint64
)

// ParseConfigKey 解析 NT_CONFIG_KEY：64 位 hex、base64（16/24/32 字节）或裸 32 字节。
func ParseConfigKey(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("secret: empty config key")
	}
	if len(raw) == 64 {
		if b, err := hex.DecodeString(raw); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	if b, err := base64.StdEncoding.DecodeString(raw); err == nil && (len(b) == 16 || len(b) == 24 || len(b) == 32) {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(raw); err == nil && (len(b) == 16 || len(b) == 24 || len(b) == 32) {
		return b, nil
	}
	if len(raw) == 32 {
		return []byte(raw), nil
	}
	return nil, fmt.Errorf("secret: config key must be 32 raw bytes, 64 hex chars or base64 of 16/24/32 bytes")
}

func configKeyFile() string {
	if path := strings.TrimSpace(os.Getenv(ConfigKeyFileEnv)); path != "" {
		return path
	}
	return DefaultConfigKeyFile
}

// SiblingFile 返回与主密钥文件同目录的路径，供同样需要私密落盘的文件使用。
func SiblingFile(name string) string { return filepath.Join(filepath.Dir(configKeyFile()), name) }

// LoadConfigKey 先读 NT_CONFIG_KEY，再读密钥文件（不存在则生成）。返回来源 env|file。
func LoadConfigKey() ([]byte, string, error) { return loadConfigKey(LoadKey) }

func loadConfigKey(load func(string) ([]byte, error)) ([]byte, string, error) {
	if raw := strings.TrimSpace(os.Getenv(ConfigKeyEnv)); raw != "" {
		key, err := ParseConfigKey(raw)
		if err != nil {
			return nil, "env", fmt.Errorf("%s: %w", ConfigKeyEnv, err)
		}
		return key, "env", nil
	}
	key, err := load(configKeyFile())
	if err != nil {
		return nil, "file", err
	}
	return key, "file", nil
}

// ConfigKey 返回进程内缓存的配置主密钥，没有密钥文件时生成一份。只缓存成功结果：
// 分容器部署时别的进程稍后才写出密钥文件，缓存失败会让本进程到重启前都解不开密文。
func ConfigKey() ([]byte, error) { return configKey(LoadKey) }

func configKey(load func(string) ([]byte, error)) ([]byte, error) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	if cfgKey != nil {
		return cfgKey, nil
	}
	key, source, err := loadConfigKey(load)
	cfgSource = source
	if err != nil {
		return nil, err
	}
	cfgKey, cfgFingerprint = key, Fingerprint(key)
	return cfgKey, nil
}

// ConfigKeyStatus 返回主密钥来源、指纹与是否可用（供启动日志与运维只读区）。
func ConfigKeyStatus() (source, fingerprint string, err error) {
	_, err = ConfigKey()
	cfgMu.Lock()
	defer cfgMu.Unlock()
	return cfgSource, cfgFingerprint, err
}

// Fingerprint 是主密钥指纹：SHA-256 前 8 字节的 hex（16 字符），只用于核对备份。
func Fingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:8])
}

// EncryptValue 把明文加密成可直接入库的字符串。密钥不可用时返回错误（调用方必须拒绝写入）。
func EncryptValue(plain string) (string, error) {
	key, err := ConfigKey()
	if err != nil {
		return "", err
	}
	sealed, err := Encrypt(key, []byte(plain))
	if err != nil {
		return "", err
	}
	return CipherPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptValue 解出 EncryptValue 的结果；无前缀视为旧明文原样返回。
func DecryptValue(value string) (string, error) {
	if !strings.HasPrefix(value, CipherPrefix) {
		return value, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, CipherPrefix))
	if err != nil {
		return "", fmt.Errorf("secret: ciphertext is not valid base64")
	}
	// 有密文而没有密钥文件，说明密钥丢了：这里不能顺手生成新钥，
	// 否则下次保存会改用新钥，把「从备份找回旧钥」这条路也堵死。
	key, err := configKey(readKey)
	if err != nil {
		decryptFails.Add(1)
		return "", err
	}
	plain, err := Decrypt(key, raw)
	if err != nil {
		decryptFails.Add(1)
		return "", err
	}
	return string(plain), nil
}

// IsEncrypted 判断值是否已是本方案密文。
func IsEncrypted(value string) bool { return strings.HasPrefix(value, CipherPrefix) }

// DecryptFailures 返回进程内解密失败次数（密钥不匹配的可见信号）。
func DecryptFailures() uint64 { return decryptFails.Load() }

// Encrypt 用 AES-GCM 加密令牌和密钥。key 必须是 16、24 或 32 字节。
func Encrypt(key, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secret: gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

// Decrypt 解出 Encrypt 的结果。
func Decrypt(key, sealed []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secret: gcm: %w", err)
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, fmt.Errorf("secret: ciphertext too short")
	}
	nonce, body := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, body, nil)
	if err != nil {
		return nil, fmt.Errorf("secret: decrypt: %w", err)
	}
	return plain, nil
}

func readKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) != 16 && len(b) != 24 && len(b) != 32 {
		return nil, fmt.Errorf("secret: key length %d", len(b))
	}
	return b, nil
}

// LoadKey 读取密钥文件。文件不存在时生成 32 字节并写成仅当前用户可读。
// 多个服务共用一个 secrets 目录且同时首启：先写临时文件再硬链接到位，只有一个能成功，
// 其余改读胜者的密钥；直接写目标文件会各拿各的钥，重启后先前的密文就解不开了。
func LoadKey(path string) ([]byte, error) {
	b, err := readKey(path)
	if err == nil || !os.IsNotExist(err) {
		return b, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".key-*") // CreateTemp 固定 0600
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(key)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if os.IsExist(err) {
			return readKey(path)
		}
		// 个别挂载卷不支持硬链接：退回独占创建。
		f, createErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if os.IsExist(createErr) {
			time.Sleep(50 * time.Millisecond)
			return readKey(path)
		}
		if createErr != nil {
			return nil, createErr
		}
		_, err = f.Write(key)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, err
		}
	}
	return key, nil
}
