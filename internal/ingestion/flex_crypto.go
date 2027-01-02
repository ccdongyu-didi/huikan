package ingestion

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const flexFormat = 1

var (
	errFlexKey    = errors.New("连接密钥不可用，请联系部署者检查密钥文件")
	errFlexLocked = errors.New("无法解密当前连接，请恢复原密钥或删除连接后重新配置")
)

type flexKey struct {
	box cipher.AEAD
	id  string
}

// Read on demand so that a missing mount does not prevent access to the ledger.
func readFlexKey() (flexKey, error) {
	path := strings.TrimSpace(os.Getenv("HUIKAN_FLEX_KEY_FILE"))
	if path == "" {
		return flexKey{}, errFlexKey
	}
	file, err := os.Open(path)
	if err != nil {
		return flexKey{}, errFlexKey
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0037 != 0 || info.Size() > 256 {
		return flexKey{}, errFlexKey
	}
	data, err := io.ReadAll(io.LimitReader(file, 257))
	if err != nil || len(data) > 256 {
		return flexKey{}, errFlexKey
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(raw) != 32 {
		return flexKey{}, errFlexKey
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return flexKey{}, errFlexKey
	}
	box, err := cipher.NewGCM(block)
	if err != nil {
		return flexKey{}, errFlexKey
	}
	id := sha256.Sum256(raw)
	return flexKey{box, hex.EncodeToString(id[:])}, nil
}

func (r flexRecord) associatedData(binding string) []byte {
	return []byte(fmt.Sprintf("huikan/ibkr-flex/%d/%s/%d/%s", r.format, binding, r.revision, r.keyID))
}

func (r *flexRecord) seal(key flexKey, binding string, values flexValues) error {
	if binding == "" || key.box == nil {
		return errFlexKey
	}
	plain, err := json.Marshal(values)
	if err != nil {
		return errFlexLocked
	}
	r.format, r.keyID = flexFormat, key.id
	r.nonce = make([]byte, key.box.NonceSize())
	if _, err = io.ReadFull(rand.Reader, r.nonce); err != nil {
		return errFlexKey
	}
	r.ciphertext = key.box.Seal(nil, r.nonce, plain, r.associatedData(binding))
	return nil
}

func (r flexRecord) open(key flexKey, binding string) (flexValues, error) {
	if key.box == nil {
		return flexValues{}, errFlexKey
	}
	if binding == "" || r.format != flexFormat || r.keyID != key.id || len(r.nonce) != key.box.NonceSize() {
		return flexValues{}, errFlexLocked
	}
	raw, err := key.box.Open(nil, r.nonce, r.ciphertext, r.associatedData(binding))
	var v flexValues
	if err != nil || json.Unmarshal(raw, &v) != nil || v.validate() != nil {
		return flexValues{}, errFlexLocked
	}
	return v, nil
}
