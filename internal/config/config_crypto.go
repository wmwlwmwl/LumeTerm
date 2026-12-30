package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/pbkdf2"
)

func (c *ConfigManager) encrypt(text string) (string, error) {
	// ponytail: 配置明文存储（见 NewConfigManager），恒等返回；保留签名避免改动 30+ 调用点
	return text, nil
}

func (c *ConfigManager) decrypt(hexText string) string {
	if hexText == "" {
		return ""
	}
	// 旧密文（hex+GCM）解开返回明文；否则视为已是明文原样返回。
	// 误判兜底：明文恰好是合法 hex 时 GCM.Open 必失败，同样原样返回。
	ciphertext, err := hex.DecodeString(hexText)
	if err != nil || len(ciphertext) < c.gcm.NonceSize() {
		return hexText
	}
	nonce, ct := ciphertext[:c.gcm.NonceSize()], ciphertext[c.gcm.NonceSize():]
	plaintext, err := c.gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return hexText
	}
	return string(plaintext)
}

const (
	// LUMETERM2 为当前密文格式前缀；LUMIN2 为改名前旧前缀，读取兼容。
	// 退役计划（含 .lumin2 扩展名识别、synchelper isBackupName 双后缀、
	// hasBackupPrefix/trimBackupPrefix 的旧分支）：云端旧备份会被滚动清理自然消失，
	// 但用户手里的 .lumin2 导出文件属长期资产，删除兼容即拒收老备份文件。
	// 建议保留至 v2.0 或发布明确的弃用公告后再删。
	lumeterm2Prefix     = "LUMETERM2:"
	legacyLumin2Prefix  = "LUMIN2:"
	lumeterm2Iterations = 210000
	lumeterm2HeaderSize = 1 + 4 + 16 + 12
)

var (
	errRecoveryPassword              = errors.New("恢复密码错误")
	errRecoveryPasswordResetRequired = errors.New("RECOVERY_PASSWORD_RESET_REQUIRED")
)

// hasBackupPrefix 判断是否为受支持的密文（新 LUMETERM2: 或旧 LUMIN2:）
func hasBackupPrefix(text string) bool {
	return strings.HasPrefix(text, lumeterm2Prefix) || strings.HasPrefix(text, legacyLumin2Prefix)
}

// trimBackupPrefix 去掉密文前缀（新旧皆可）
func trimBackupPrefix(text string) string {
	if strings.HasPrefix(text, lumeterm2Prefix) {
		return text[len(lumeterm2Prefix):]
	}
	return strings.TrimPrefix(text, legacyLumin2Prefix)
}

func encryptLUMETERM2(text, password string) (string, error) {
	salt, nonce := make([]byte, 16), make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	return encryptLUMETERM2WithSaltNonce(text, password, salt, nonce)
}

func encryptLUMETERM2WithSaltNonce(text, password string, salt, nonce []byte) (string, error) {
	if len(salt) != 16 || len(nonce) != 12 {
		return "", fmt.Errorf("LUMETERM2 salt/nonce 长度无效")
	}
	key := pbkdf2.Key([]byte(password), salt, lumeterm2Iterations, 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("aes.NewCipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("cipher.NewGCM: %w", err)
	}
	payload := make([]byte, lumeterm2HeaderSize)
	payload[0] = 2
	binary.BigEndian.PutUint32(payload[1:5], lumeterm2Iterations)
	copy(payload[5:21], salt)
	copy(payload[21:33], nonce)
	payload = gcm.Seal(payload, nonce, []byte(text), nil)
	return lumeterm2Prefix + base64.StdEncoding.EncodeToString(payload), nil
}

func decryptLUMETERM2(text, password string) (string, error) {
	if !hasBackupPrefix(text) {
		return "", fmt.Errorf("缺少 LUMETERM2 前缀")
	}
	payload, err := base64.StdEncoding.DecodeString(trimBackupPrefix(text))
	if err != nil {
		return "", fmt.Errorf("LUMETERM2 Base64 无效: %w", err)
	}
	if len(payload) < lumeterm2HeaderSize+16 {
		return "", fmt.Errorf("LUMETERM2 数据长度不足")
	}
	if payload[0] != 2 {
		return "", fmt.Errorf("不支持的 LUMETERM2 版本: %d", payload[0])
	}
	iterations := binary.BigEndian.Uint32(payload[1:5])
	if iterations < 100000 || iterations > 2000000 {
		return "", fmt.Errorf("LUMETERM2 迭代次数无效: %d", iterations)
	}
	key := pbkdf2.Key([]byte(password), payload[5:21], int(iterations), 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("LUMETERM2 密钥无效: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("LUMETERM2 GCM 初始化失败: %w", err)
	}
	plaintext, err := gcm.Open(nil, payload[21:33], payload[33:], nil)
	if err != nil {
		return "", fmt.Errorf("%w，请确认密码是否正确", errRecoveryPassword)
	}
	return string(plaintext), nil
}
