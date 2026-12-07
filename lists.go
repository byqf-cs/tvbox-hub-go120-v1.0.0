package main

// 列表类数据的统一编辑入口。
// 与 server.js 的 editConfigs / editSources / editPending / editMessages 语义一致：
// 回调拿到的是当前列表，返回的切片写盘；返回 nil 表示「原地改过了，按原样落盘」。
func editList(path string, fn func([]map[string]interface{}) []map[string]interface{}, touchData bool) []map[string]interface{} {
	dataMu.Lock()
	list := loadList(path)
	next := fn(list)
	if next == nil {
		next = list
	}
	_ = saveList(path, next)
	dataMu.Unlock()
	if touchData {
		bumpDataUpdatedAt()
	}
	return next
}

func editSources(fn func([]map[string]interface{}) []map[string]interface{}) []map[string]interface{} {
	return editList(sourcesF, fn, false)
}

func editPending(fn func([]map[string]interface{}) []map[string]interface{}) []map[string]interface{} {
	return editList(pendingF, fn, false)
}

func editMessages(fn func([]map[string]interface{}) []map[string]interface{}) []map[string]interface{} {
	return editList(msgF, fn, false)
}

func editUsers(fn func([]map[string]interface{}) []map[string]interface{}) []map[string]interface{} {
	return editList(usersF, fn, false)
}

func savePending(list []map[string]interface{}) error { return saveList(pendingF, list) }
func saveSources(list []map[string]interface{}) error { return saveList(sourcesF, list) }
func saveMessages(list []map[string]interface{}) error { return saveList(msgF, list) }
func saveUsers(list []map[string]interface{}) error   { return saveList(usersF, list) }

func findIndexByID(list []map[string]interface{}, id string) int {
	for i, it := range list {
		if str(it, "id") == id {
			return i
		}
	}
	return -1
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// sliceTail 返回 list 的前 n 条（n<=0 时原样返回），对应 JS 的 slice(0, n)
func sliceTail(list []map[string]interface{}, n int) []map[string]interface{} {
	if n <= 0 || n >= len(list) {
		return list
	}
	return list[:n]
}
