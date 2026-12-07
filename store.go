package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

/* ------------------------- 数据目录 ------------------------- */

var (
	dataDir    string
	configsF   string
	pendingF   string
	sourcesF   string
	settingsF  string
	checksF    string
	favF       string
	siteF      string
	authF      string
	usersF     string
	msgF       string
	abuseF     string
	bansF      string
	secretF    string
	discoverF  string
	ghAuthF    string
	dataMu     sync.Mutex
)

func resolveDataDir() string {
	if env := strings.TrimSpace(os.Getenv("TVBOX_DATA_DIR")); env != "" {
		if err := os.MkdirAll(env, 0o755); err == nil {
			abs, err := filepath.Abs(env)
			if err == nil {
				return abs
			}
		}
	}
	// config.ini 里的 data_dir（支持相对路径：相对程序所在目录）
	if appCfg != nil && strings.TrimSpace(appCfg.DataDir) != "" {
		dir := strings.TrimSpace(appCfg.DataDir)
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(exeDir(), dir)
		}
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if abs, err := filepath.Abs(dir); err == nil {
				return abs
			}
		}
	}
	beside := filepath.Join(exeDir(), "data")
	if err := os.MkdirAll(beside, 0o755); err == nil {
		if f, err := os.CreateTemp(beside, ".wtest"); err == nil {
			f.Close()
			os.Remove(f.Name())
			return beside
		}
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = exeDir()
	}
	fb := filepath.Join(base, "TvBoxHub", "data")
	_ = os.MkdirAll(fb, 0o755)
	return fb
}

func initPaths() {
	dataDir = resolveDataDir()
	configsF = filepath.Join(dataDir, "configs.json")
	pendingF = filepath.Join(dataDir, "pending.json")
	sourcesF = filepath.Join(dataDir, "sources.json")
	settingsF = filepath.Join(dataDir, "settings.json")
	checksF = filepath.Join(dataDir, "checks.json")
	favF = filepath.Join(dataDir, "favorites.json")
	siteF = filepath.Join(dataDir, "site.json")
	authF = filepath.Join(dataDir, "auth.json")
	usersF = filepath.Join(dataDir, "users.json")
	msgF = filepath.Join(dataDir, "messages.json")
	abuseF = filepath.Join(dataDir, "abuse.json")
	bansF = filepath.Join(dataDir, "bans.json")
	secretF = filepath.Join(dataDir, ".secret")
	discoverF = filepath.Join(dataDir, "discover.json")
	ghAuthF = filepath.Join(dataDir, "gh.json")
}

/* ------------------------- 原子读写 ------------------------- */

func readJSONFile(path string, dst interface{}) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return errors.New("empty")
	}
	return json.Unmarshal(b, dst)
}

// writeJSONFile 等价于 Node 的 tmp + rename：写一半崩了也不会留下坏文件。
func writeJSONFile(path string, v interface{}, perm os.FileMode) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

/* ------------------------- 列表类数据 ------------------------- */

func loadList(path string) []map[string]interface{} {
	var list []map[string]interface{}
	if err := readJSONFile(path, &list); err != nil || list == nil {
		return []map[string]interface{}{}
	}
	return list
}

func saveList(path string, list []map[string]interface{}) error {
	if list == nil {
		list = []map[string]interface{}{}
	}
	return writeJSONFile(path, list, 0o644)
}

func loadConfigs() []map[string]interface{} { return loadList(configsF) }
func saveConfigs(l []map[string]interface{}) error { return saveList(configsF, l) }

// editConfigs 复刻 server.js 的语义：回调原地改，返回值写盘；无论是否为空都落盘。
func editConfigs(fn func([]map[string]interface{}) []map[string]interface{}) []map[string]interface{} {
	dataMu.Lock()
	defer dataMu.Unlock()
	list := loadConfigs()
	next := fn(list)
	if next == nil {
		next = list
	}
	_ = saveConfigs(next)
	bumpDataUpdatedAt()
	return next
}

func loadChecks() map[string]map[string]interface{} {
	out := map[string]map[string]interface{}{}
	if err := readJSONFile(checksF, &out); err != nil || out == nil {
		return map[string]map[string]interface{}{}
	}
	return out
}

func saveChecks(m map[string]map[string]interface{}) error { return writeJSONFile(checksF, m, 0o644) }

func loadSite() map[string]interface{} {
	m := map[string]interface{}{}
	if err := readJSONFile(siteF, &m); err != nil || m == nil {
		return map[string]interface{}{}
	}
	return m
}

func saveSite(m map[string]interface{}) error {
	if m == nil {
		m = map[string]interface{}{}
	}
	return writeJSONFile(siteF, m, 0o644)
}

func loadMessages() []map[string]interface{} { return loadList(msgF) }
func loadPending() []map[string]interface{}  { return loadList(pendingF) }
func loadSources() []map[string]interface{}  { return loadList(sourcesF) }
func loadUsers() []map[string]interface{}    { return loadList(usersF) }
func loadBans() []map[string]interface{}     { return loadList(bansF) }
