package config

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"lumeterm/internal/aitypes"
	"lumeterm/internal/atomicfile"
	"os"
	"strconv"
	"time"
)

func (c *ConfigManager) GetCredentials() []Credential {
	c.mu.RLock()
	if !c.credCacheDirty && c.credCache != nil {
		result := make([]Credential, len(c.credCache))
		copy(result, c.credCache)
		c.mu.RUnlock()
		return result
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.credCacheDirty && c.credCache != nil {
		result := make([]Credential, len(c.credCache))
		copy(result, c.credCache)
		return result
	}
	creds := c.getCredentialsLocked()
	c.credCache = creds
	c.credCacheDirty = false
	result := make([]Credential, len(creds))
	copy(result, creds)
	return result
}

// getCredentialsLocked 读取凭据列表，调用方需持有 c.mu
func (c *ConfigManager) getCredentialsLocked() []Credential {
	data, err := os.ReadFile(c.credFile)
	if err != nil {
		return []Credential{}
	}
	var creds []Credential
	if err := json.Unmarshal(data, &creds); err != nil {
		log.Printf("[getCredentialsLocked] json.Unmarshal failed: %v", err)
		return []Credential{}
	}
	for i := range creds {
		creds[i].Password = c.decrypt(creds[i].Password)
		creds[i].Passphrase = c.decrypt(creds[i].Passphrase)
		creds[i].PrivateKey = c.decryptOrPassthrough(creds[i].PrivateKey)
	}
	return creds
}

func (c *ConfigManager) GetCredentialByID(id string) (Credential, bool) {
	creds := c.GetCredentials()
	for _, cr := range creds {
		if cr.ID == id {
			return cr, true
		}
	}
	return Credential{}, false
}

func (c *ConfigManager) GetCredentialsMasked() []Credential {
	creds := c.GetCredentials()
	for i := range creds {
		if creds[i].Password != "" {
			creds[i].Password = "****"
		}
		if creds[i].PrivateKey != "" {
			creds[i].PrivateKey = "[key configured]"
		}
		if creds[i].Passphrase != "" {
			creds[i].Passphrase = "****"
		}
	}
	return creds
}

func (c *ConfigManager) SaveCredential(cred Credential) Credential {
	return c.saveCredential(cred, false)
}

func (c *ConfigManager) SaveCredentialNoSync(cred Credential) Credential {
	return c.saveCredential(cred, true)
}

func (c *ConfigManager) saveCredential(cred Credential, noSync bool) Credential {
	c.mu.Lock()
	defer c.mu.Unlock()
	creds := c.getCredentialsLocked()

	if cred.ID == "" {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			cred.ID = strconv.FormatInt(time.Now().UnixNano(), 10)
		} else {
			cred.ID = fmt.Sprintf("%x", b)
		}
		creds = append(creds, cred)
	} else {
		found := false
		for i, existing := range creds {
			if existing.ID == cred.ID {
				if cred.Password == "" && existing.Password != "" {
					cred.Password = existing.Password
				}
				if cred.PrivateKey == "" && existing.PrivateKey != "" {
					cred.PrivateKey = existing.PrivateKey
				}
				if cred.Passphrase == "" && existing.Passphrase != "" {
					cred.Passphrase = existing.Passphrase
				}
				creds[i] = cred
				found = true
				break
			}
		}
		if !found {
			creds = append(creds, cred)
		}
	}

	cred.LastModified = time.Now().UnixMilli()
	for i, s := range creds {
		if s.ID == cred.ID {
			creds[i].LastModified = cred.LastModified
			break
		}
	}

	if err := c.saveCredentialsFile(creds); err != nil {
		log.Printf("[SaveCredential] failed to save credentials: %v", err)
	}
	c.clearCredentialTombstonesLocked([]string{cred.ID})
	c.credCacheDirty = true
	c.bumpSnapshotTime()
	if !noSync {
		go c.AutoSync()
	}
	return cred
}

func (c *ConfigManager) DeleteCredential(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	conns := c.getConnectionsLocked()
	// 检查是否有连接引用此凭据
	for _, conn := range conns {
		if conn.CredentialID == id {
			refName := conn.Name
			if refName == "" {
				refName = conn.Host
			}
			return fmt.Errorf("该凭据仍被服务器「%s」引用，无法删除", refName)
		}
	}

	creds := c.getCredentialsLocked()
	filtered := make([]Credential, 0, len(creds))
	for _, cr := range creds {
		if cr.ID != id {
			filtered = append(filtered, cr)
		}
	}
	if err := c.saveCredentialsFile(filtered); err != nil {
		log.Printf("[DeleteCredential] failed to save credentials: %v", err)
	}
	c.addCredentialTombstonesLocked([]string{id}, time.Now().UnixMilli())
	c.credCacheDirty = true
	c.bumpSnapshotTime()
	go c.AutoSync()
	return nil
}

// saveCredentialsFile 加密并原子写入凭据列表，调用方需持有 c.mu
func (c *ConfigManager) saveCredentialsFile(creds []Credential) error {
	toSave := make([]Credential, len(creds))
	copy(toSave, creds)
	for i := range toSave {
		encPass, err := c.encrypt(toSave[i].Password)
		if err != nil {
			return fmt.Errorf("encrypt password: %w", err)
		}
		encPhrase, err := c.encrypt(toSave[i].Passphrase)
		if err != nil {
			return fmt.Errorf("encrypt passphrase: %w", err)
		}
		encKey, err := c.encrypt(toSave[i].PrivateKey)
		if err != nil {
			return fmt.Errorf("encrypt privateKey: %w", err)
		}
		toSave[i].Password = encPass
		toSave[i].Passphrase = encPhrase
		toSave[i].PrivateKey = encKey
	}
	data, err := json.MarshalIndent(toSave, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}
	if err := atomicfile.Write(c.credFile, data, 0600); err != nil {
		return err
	}
	c.bumpSyncDataVersion()
	return nil
}

// ImportConnections 合并导入节点：按 host+port+username 判重，本地已存在则跳过，仅新增。
// incoming 为待导入的明文节点列表，incomingCreds 为待导入的明文凭据列表。
// 走 saveConnectionsFile/saveCredentialsFile 自动加密 + 原子写，并触发云同步。
func (c *ConfigManager) ImportConnections(incoming []Connection, incomingCreds []Credential, incomingProxyNodes ...[]aitypes.AIProxyNode) (ImportResult, error) {
	c.mu.Lock()
	localConns := c.getConnectionsLocked()
	localCreds := c.getCredentialsLocked()
	localProxyNodes := c.GetAIProxyNodes()

	toAdd, result := mergeImport(localConns, incoming)
	incomingCreds = filterImportCredentialsForConnections(incomingCreds, toAdd)
	var importProxyNodes []aitypes.AIProxyNode
	if len(incomingProxyNodes) > 0 {
		importProxyNodes = filterImportProxyNodesForConnections(incomingProxyNodes[0], toAdd)
	}
	if len(toAdd) == 0 && len(incomingCreds) == 0 && len(importProxyNodes) == 0 {
		c.mu.Unlock()
		// 无需新增任何数据，直接返回统计（仍可能全是重复）
		return result, nil
	}

	toAddCreds, credIDMap := mergeImportCredentials(localCreds, incomingCreds)
	var proxyIDMap map[string]string
	var toAddProxyNodes []aitypes.AIProxyNode
	if len(importProxyNodes) > 0 {
		toAddProxyNodes, proxyIDMap = mergeImportProxyNodes(localProxyNodes, importProxyNodes)
	}
	applyImportReferenceMappings(toAdd, credIDMap, proxyIDMap)

	// 合并节点
	if len(toAdd) > 0 {
		mergedConns := make([]Connection, 0, len(localConns)+len(toAdd))
		mergedConns = append(mergedConns, localConns...)
		mergedConns = append(mergedConns, toAdd...)
		if err := c.saveConnectionsFile(mergedConns); err != nil {
			c.mu.Unlock()
			return result, fmt.Errorf("保存导入的节点失败: %w", err)
		}
		c.connCacheDirty = true
	}

	// 合并凭据（按 ID 去重）
	if len(toAddCreds) > 0 {
		mergedCreds := make([]Credential, 0, len(localCreds)+len(toAddCreds))
		mergedCreds = append(mergedCreds, localCreds...)
		mergedCreds = append(mergedCreds, toAddCreds...)
		if err := c.saveCredentialsFile(mergedCreds); err != nil {
			c.mu.Unlock()
			return result, fmt.Errorf("保存导入的凭据失败: %w", err)
		}
		c.credCacheDirty = true
	}
	c.mu.Unlock()

	if len(toAddProxyNodes) > 0 {
		mergedProxyNodes := make([]aitypes.AIProxyNode, 0, len(localProxyNodes)+len(toAddProxyNodes))
		mergedProxyNodes = append(mergedProxyNodes, localProxyNodes...)
		mergedProxyNodes = append(mergedProxyNodes, toAddProxyNodes...)
		if err := c.SaveAIProxyNodes(mergedProxyNodes); err != nil {
			return result, fmt.Errorf("保存导入的代理节点失败: %w", err)
		}
	}

	c.bumpSnapshotTime()
	go c.AutoSync()
	return result, nil
}

// ResolveConnectionAuth 如果 Connection 引用了 Credential，返回用凭据填充认证字段的副本
func (c *ConfigManager) ResolveConnectionAuth(conn Connection) Connection {
	if conn.CredentialID == "" {
		return conn
	}
	cred, ok := c.GetCredentialByID(conn.CredentialID)
	if !ok {
		log.Printf("[ResolveConnectionAuth] credential %s not found for connection %s, using inline fields", conn.CredentialID, conn.ID)
		return conn
	}
	conn.AuthMethod = cred.AuthMethod
	conn.Username = cred.Username
	conn.Password = cred.Password
	conn.PrivateKey = cred.PrivateKey
	conn.Passphrase = cred.Passphrase
	return conn
}
