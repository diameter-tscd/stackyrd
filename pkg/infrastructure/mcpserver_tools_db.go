package infrastructure

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func (m *MCPServer) dbLimits() (timeout time.Duration, maxRows int) {
	eff := m.resolveEffective()
	eff.mu.RLock()
	timeout, maxRows = eff.dbTimeout, eff.dbMaxRows
	eff.mu.RUnlock()
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if timeout > 60*time.Second {
		timeout = 60 * time.Second
	}
	if maxRows <= 0 {
		maxRows = 100
	}
	if maxRows > 500 {
		maxRows = 500
	}
	return timeout, maxRows
}

func (m *MCPServer) dbWriteAllowed() bool {
	eff := m.resolveEffective()
	eff.mu.RLock()
	defer eff.mu.RUnlock()
	return eff.dbEnabled && !eff.dbReadOnly
}

func argInt(args map[string]any, key string, def int) int {
	if v, ok := args[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		case int64:
			return int(n)
		}
	}
	return def
}

func (m *MCPServer) toolDB(args map[string]any) (string, bool) {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	switch action {
	case "", "status", "list":
		return m.dbStatus(), false
	case "pg_query", "pgquery", "query":
		return m.dbPGQuery(args)
	case "pg_exec", "pgexec", "exec":
		return m.dbPGExec(args)
	case "mongo_find", "find":
		return m.dbMongoFind(args)
	case "mongo_collections", "collections":
		return m.dbMongoCollections(args)
	case "mongo_write", "mongowrite":
		return m.dbMongoWrite(args)
	case "redis_get", "get":
		return m.dbRedisGet(args)
	case "redis_scan", "scan":
		return m.dbRedisScan(args)
	case "redis_write", "rediswrite":
		return m.dbRedisWrite(args)
	default:
		return marshalJSON(map[string]any{"error": "unknown db action: " + action, "allowed": []string{"status", "pg_query", "pg_exec", "mongo_find", "mongo_collections", "mongo_write", "redis_get", "redis_scan", "redis_write"}}), true
	}
}

func (m *MCPServer) pgConn(name string) (*PostgresManager, string, *jsonRPCErr) {
	comp, ok := GetGlobalRegistry().Get("postgres")
	if !ok {
		return nil, "", &jsonRPCErr{Code: -32602, Message: "postgres not registered or disabled"}
	}
	mgr, ok := comp.(*PostgresConnectionManager)
	if !ok {
		return nil, "", &jsonRPCErr{Code: -32602, Message: "invalid postgres manager type"}
	}
	if strings.TrimSpace(name) != "" {
		conn, ok := mgr.GetConnection(strings.TrimSpace(name))
		if !ok || conn == nil || conn.DB == nil {
			return nil, "", &jsonRPCErr{Code: -32602, Message: "postgres connection not found or not connected: " + name}
		}
		return conn, strings.TrimSpace(name), nil
	}
	conn, ok := mgr.GetDefaultConnection()
	if !ok || conn == nil || conn.DB == nil {
		return nil, "", &jsonRPCErr{Code: -32602, Message: "postgres has no connected default connection"}
	}
	return conn, "default", nil
}

func (m *MCPServer) mongoConn(name string) (*MongoManager, string, *jsonRPCErr) {
	comp, ok := GetGlobalRegistry().Get("mongo")
	if !ok {
		return nil, "", &jsonRPCErr{Code: -32602, Message: "mongo not registered or disabled"}
	}
	mgr, ok := comp.(*MongoConnectionManager)
	if !ok {
		return nil, "", &jsonRPCErr{Code: -32602, Message: "invalid mongo manager type"}
	}
	if strings.TrimSpace(name) != "" {
		conn, ok := mgr.GetConnection(strings.TrimSpace(name))
		if !ok || conn == nil || conn.Client == nil {
			return nil, "", &jsonRPCErr{Code: -32602, Message: "mongo connection not found or not connected: " + name}
		}
		return conn, strings.TrimSpace(name), nil
	}
	conn, ok := mgr.GetDefaultConnection()
	if !ok || conn == nil || conn.Client == nil {
		return nil, "", &jsonRPCErr{Code: -32602, Message: "mongo has no connected default connection"}
	}
	return conn, "default", nil
}

func (m *MCPServer) redisConn() (*RedisManager, *jsonRPCErr) {
	comp, ok := GetGlobalRegistry().Get("redis")
	if !ok {
		return nil, &jsonRPCErr{Code: -32602, Message: "redis not registered or disabled"}
	}
	mgr, ok := comp.(*RedisManager)
	if !ok || mgr == nil || mgr.Client == nil {
		return nil, &jsonRPCErr{Code: -32602, Message: "redis not connected"}
	}
	return mgr, nil
}

func (m *MCPServer) dbStatus() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	writeEnabled := eff.dbEnabled
	eff.mu.RUnlock()
	out := map[string]any{"writes_enabled": writeEnabled}
	if comp, ok := GetGlobalRegistry().Get("postgres"); ok {
		if mgr, ok := comp.(*PostgresConnectionManager); ok {
			names := make([]string, 0)
			for n := range mgr.GetAllConnections() {
				names = append(names, n)
			}
			slices.Sort(names)
			out["postgres"] = map[string]any{"registered": true, "connected": len(names) > 0, "connections": names, "status": comp.GetStatus()}
		} else {
			out["postgres"] = map[string]any{"registered": true, "connected": false, "error": "invalid manager type"}
		}
	} else {
		out["postgres"] = map[string]any{"registered": false, "connected": false}
	}
	if comp, ok := GetGlobalRegistry().Get("mongo"); ok {
		if mgr, ok := comp.(*MongoConnectionManager); ok {
			names := make([]string, 0)
			for n := range mgr.GetAllConnections() {
				names = append(names, n)
			}
			slices.Sort(names)
			out["mongo"] = map[string]any{"registered": true, "connected": len(names) > 0, "connections": names, "status": comp.GetStatus()}
		} else {
			out["mongo"] = map[string]any{"registered": true, "connected": false, "error": "invalid manager type"}
		}
	} else {
		out["mongo"] = map[string]any{"registered": false, "connected": false}
	}
	if comp, ok := GetGlobalRegistry().Get("redis"); ok {
		st := comp.GetStatus()
		connected, _ := st["connected"].(bool)
		out["redis"] = map[string]any{"registered": true, "connected": connected, "status": st}
	} else {
		out["redis"] = map[string]any{"registered": false, "connected": false}
	}
	return marshalJSON(out)
}

// isReadOnlySQL reports whether q is a single read-only statement.
func isReadOnlySQL(q string) (string, bool) {
	s := strings.TrimSpace(q)
	for s != "" {
		if strings.HasPrefix(s, "--") {
			if i := strings.Index(s, "\n"); i >= 0 {
				s = strings.TrimSpace(s[i+1:])
				continue
			}
			return "", false
		}
		if strings.HasPrefix(s, "/*") {
			if i := strings.Index(s, "*/"); i >= 0 {
				s = strings.TrimSpace(s[i+2:])
				continue
			}
			return "", false
		}
		break
	}
	core := strings.TrimSpace(strings.TrimSuffix(s, ";"))
	if core == "" || strings.Contains(core, ";") {
		return "", false
	}
	first := strings.ToUpper(core)
	if i := strings.IndexFunc(first, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '(' }); i >= 0 {
		first = first[:i]
	}
	switch first {
	case "SELECT", "WITH", "EXPLAIN":
		return core, true
	default:
		return "", false
	}
}

func (m *MCPServer) dbPGQuery(args map[string]any) (string, bool) {
	sqlStr := strings.TrimSpace(argString(args, "sql"))
	if sqlStr == "" {
		return `{"error":"param 'sql' is required"}`, true
	}
	if len(sqlStr) > 64<<10 {
		return `{"error":"sql exceeds 64KiB cap"}`, true
	}
	core, ok := isReadOnlySQL(sqlStr)
	if !ok {
		return marshalJSON(map[string]any{"error": "pg_query accepts a single read-only statement (SELECT/WITH/EXPLAIN); mutating DDL/DML rejected"}), true
	}
	conn, connName, rpcErr := m.pgConn(argString(args, "connection"))
	if rpcErr != nil {
		return marshalJSON(map[string]any{"error": rpcErr.Message}), true
	}
	timeout, maxRows := m.dbLimits()
	limit := argInt(args, "limit", 0)
	if limit == 0 {
		limit = argInt(args, "max_rows", maxRows)
	}
	if limit <= 0 {
		limit = maxRows
	}
	if limit > maxRows {
		limit = maxRows
	}
	// Inject LIMIT for SELECT statements lacking one, as a row-cap backstop.
	upper := strings.ToUpper(core)
	if strings.HasPrefix(upper, "SELECT") &&
		!strings.Contains(upper, " LIMIT ") && !strings.HasSuffix(upper, " LIMIT") &&
		!strings.Contains(upper, " LIMIT\t") {
		sqlStr = strings.TrimRight(sqlStr, ";") + " LIMIT " + strconv.Itoa(limit)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	rows, err := conn.ExecuteRawQuery(ctx, sqlStr)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "store": "postgres", "connection": connName}), true
	}
	truncated := false
	if len(rows) > limit {
		rows = rows[:limit]
		truncated = true
	}
	return marshalJSON(map[string]any{
		"store": "postgres", "connection": connName, "count": len(rows),
		"truncated": truncated, "max_rows": limit, "rows": rows,
	}), false
}

func (m *MCPServer) dbPGExec(args map[string]any) (string, bool) {
	if !m.dbWriteAllowed() {
		return `{"error":"db writes disabled — set mcp.db_enabled=true in config.yaml"}`, true
	}
	sqlStr := strings.TrimSpace(argString(args, "sql"))
	if sqlStr == "" {
		return `{"error":"param 'sql' is required"}`, true
	}
	if len(sqlStr) > 64<<10 {
		return `{"error":"sql exceeds 64KiB cap"}`, true
	}
	core := strings.TrimSpace(strings.TrimSuffix(sqlStr, ";"))
	if core == "" || strings.Contains(core, ";") {
		return `{"error":"pg_exec accepts a single statement only"}`, true
	}
	conn, connName, rpcErr := m.pgConn(argString(args, "connection"))
	if rpcErr != nil {
		return marshalJSON(map[string]any{"error": rpcErr.Message}), true
	}
	timeout, _ := m.dbLimits()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	n, err := conn.Exec(ctx, sqlStr)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "store": "postgres", "connection": connName}), true
	}
	affected, _ := n.RowsAffected()
	return marshalJSON(map[string]any{
		"store": "postgres", "connection": connName, "rows_affected": affected,
	}), false
}

func parseJSONObject(s string) (map[string]any, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, err
	}
	if out == nil {
		return map[string]any{}, nil
	}
	return out, nil
}

func (m *MCPServer) dbMongoFind(args map[string]any) (string, bool) {
	coll := strings.TrimSpace(argString(args, "collection"))
	if coll == "" {
		return `{"error":"param 'collection' is required"}`, true
	}
	filter, err := parseJSONObject(argString(args, "filter"))
	if err != nil {
		return marshalJSON(map[string]any{"error": "invalid filter JSON: " + err.Error()}), true
	}
	conn, connName, rpcErr := m.mongoConn(argString(args, "connection"))
	if rpcErr != nil {
		return marshalJSON(map[string]any{"error": rpcErr.Message}), true
	}
	timeout, maxRows := m.dbLimits()
	limit := argInt(args, "limit", 50)
	if limit <= 0 {
		limit = 50
	}
	if limit > maxRows {
		limit = maxRows
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cur, err := conn.Find(ctx, coll, filter, options.Find().SetLimit(int64(limit)))
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "store": "mongo", "connection": connName, "collection": coll}), true
	}
	defer func() { _ = cur.Close(ctx) }()
	docs := make([]map[string]any, 0, limit)
	for cur.Next(ctx) {
		var doc map[string]any
		if err := cur.Decode(&doc); err != nil {
			return marshalJSON(map[string]any{"error": err.Error(), "store": "mongo"}), true
		}
		docs = append(docs, doc)
		if len(docs) >= limit {
			break
		}
	}
	if err := cur.Err(); err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "store": "mongo"}), true
	}
	return marshalJSON(map[string]any{
		"store": "mongo", "connection": connName, "collection": coll,
		"count": len(docs), "limit": limit, "docs": docs,
	}), false
}

func (m *MCPServer) dbMongoCollections(args map[string]any) (string, bool) {
	conn, connName, rpcErr := m.mongoConn(argString(args, "connection"))
	if rpcErr != nil {
		return marshalJSON(map[string]any{"error": rpcErr.Message}), true
	}
	timeout, _ := m.dbLimits()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	names, err := conn.ListCollections(ctx)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "store": "mongo", "connection": connName}), true
	}
	if names == nil {
		names = []string{}
	}
	return marshalJSON(map[string]any{
		"store": "mongo", "connection": connName, "count": len(names), "collections": names,
	}), false
}

func (m *MCPServer) dbMongoWrite(args map[string]any) (string, bool) {
	if !m.dbWriteAllowed() {
		return `{"error":"db writes disabled — set mcp.db_enabled=true in config.yaml"}`, true
	}
	op := strings.ToLower(strings.TrimSpace(argString(args, "op")))
	coll := strings.TrimSpace(argString(args, "collection"))
	if coll == "" {
		return `{"error":"param 'collection' is required"}`, true
	}
	conn, connName, rpcErr := m.mongoConn(argString(args, "connection"))
	if rpcErr != nil {
		return marshalJSON(map[string]any{"error": rpcErr.Message}), true
	}
	timeout, _ := m.dbLimits()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	base := map[string]any{"store": "mongo", "connection": connName, "collection": coll, "op": op}
	switch op {
	case "insert_one", "insert":
		doc, err := parseJSONObject(argString(args, "document"))
		if err != nil || len(doc) == 0 {
			if err != nil {
				return marshalJSON(map[string]any{"error": "invalid document JSON: " + err.Error()}), true
			}
			return `{"error":"param 'document' (non-empty JSON object) is required for insert_one"}`, true
		}
		res, err := conn.InsertOne(ctx, coll, doc)
		if err != nil {
			return marshalJSON(map[string]any{"error": err.Error()}), true
		}
		base["inserted_id"] = res.InsertedID
		return marshalJSON(base), false
	case "update_one", "update_many":
		filter, err := parseJSONObject(argString(args, "filter"))
		if err != nil {
			return marshalJSON(map[string]any{"error": "invalid filter JSON: " + err.Error()}), true
		}
		update, err := parseJSONObject(argString(args, "update"))
		if err != nil || len(update) == 0 {
			if err != nil {
				return marshalJSON(map[string]any{"error": "invalid update JSON: " + err.Error()}), true
			}
			return `{"error":"param 'update' (non-empty JSON object) is required"}`, true
		}
		var matched, modified int64
		var upserted any
		if op == "update_one" {
			res, err := conn.UpdateOne(ctx, coll, filter, update)
			if err != nil {
				return marshalJSON(map[string]any{"error": err.Error()}), true
			}
			matched, modified, upserted = res.MatchedCount, res.ModifiedCount, res.UpsertedID
		} else {
			res, err := conn.UpdateMany(ctx, coll, filter, update)
			if err != nil {
				return marshalJSON(map[string]any{"error": err.Error()}), true
			}
			matched, modified, upserted = res.MatchedCount, res.ModifiedCount, res.UpsertedID
		}
		base["matched"] = matched
		base["modified"] = modified
		if upserted != nil {
			base["upserted_id"] = upserted
		}
		return marshalJSON(base), false
	case "delete_one", "delete_many":
		if strings.TrimSpace(argString(args, "filter")) == "" {
			return `{"error":"param 'filter' is required for delete (pass {} to match all)"}`, true
		}
		filter, err := parseJSONObject(argString(args, "filter"))
		if err != nil {
			return marshalJSON(map[string]any{"error": "invalid filter JSON: " + err.Error()}), true
		}
		var deleted int64
		if op == "delete_one" {
			res, err := conn.DeleteOne(ctx, coll, filter)
			if err != nil {
				return marshalJSON(map[string]any{"error": err.Error()}), true
			}
			deleted = res.DeletedCount
		} else {
			res, err := conn.DeleteMany(ctx, coll, filter)
			if err != nil {
				return marshalJSON(map[string]any{"error": err.Error()}), true
			}
			deleted = res.DeletedCount
		}
		base["deleted"] = deleted
		return marshalJSON(base), false
	default:
		return marshalJSON(map[string]any{"error": "unknown mongo_write op: " + op, "allowed": []string{"insert_one", "update_one", "update_many", "delete_one", "delete_many"}}), true
	}
}

func (m *MCPServer) dbRedisGet(args map[string]any) (string, bool) {
	key := argString(args, "key")
	if key == "" {
		return `{"error":"param 'key' is required"}`, true
	}
	mgr, rpcErr := m.redisConn()
	if rpcErr != nil {
		return marshalJSON(map[string]any{"error": rpcErr.Message}), true
	}
	timeout, _ := m.dbLimits()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	val, err := mgr.Get(ctx, key)
	if err == redis.Nil {
		return marshalJSON(map[string]any{"store": "redis", "key": key, "found": false}), false
	}
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "store": "redis", "key": key}), true
	}
	return marshalJSON(map[string]any{"store": "redis", "key": key, "found": true, "value": val}), false
}

func (m *MCPServer) dbRedisScan(args map[string]any) (string, bool) {
	pattern := strings.TrimSpace(argString(args, "pattern"))
	if pattern == "" {
		pattern = "*"
	}
	if len(pattern) > 256 {
		return `{"error":"pattern too long (max 256)"}`, true
	}
	mgr, rpcErr := m.redisConn()
	if rpcErr != nil {
		return marshalJSON(map[string]any{"error": rpcErr.Message}), true
	}
	timeout, maxRows := m.dbLimits()
	limit := argInt(args, "limit", maxRows)
	if limit <= 0 {
		limit = maxRows
	}
	if limit > maxRows {
		limit = maxRows
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	keys, err := mgr.ScanKeys(ctx, pattern)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "store": "redis", "pattern": pattern}), true
	}
	truncated := false
	if len(keys) > limit {
		keys = keys[:limit]
		truncated = true
	}
	if keys == nil {
		keys = []string{}
	}
	return marshalJSON(map[string]any{
		"store": "redis", "pattern": pattern, "count": len(keys),
		"truncated": truncated, "limit": limit, "keys": keys,
	}), false
}

func (m *MCPServer) dbRedisWrite(args map[string]any) (string, bool) {
	if !m.dbWriteAllowed() {
		return `{"error":"db writes disabled — set mcp.db_enabled=true in config.yaml"}`, true
	}
	op := strings.ToLower(strings.TrimSpace(argString(args, "op")))
	if op == "" {
		op = "set"
	}
	key := argString(args, "key")
	if key == "" {
		return `{"error":"param 'key' is required"}`, true
	}
	mgr, rpcErr := m.redisConn()
	if rpcErr != nil {
		return marshalJSON(map[string]any{"error": rpcErr.Message}), true
	}
	timeout, _ := m.dbLimits()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	switch op {
	case "set":
		ttl := time.Duration(argInt(args, "ttl_seconds", 0)) * time.Second
		if ttl < 0 {
			ttl = 0
		}
		if err := mgr.Set(ctx, key, argString(args, "value"), ttl); err != nil {
			return marshalJSON(map[string]any{"error": err.Error(), "store": "redis"}), true
		}
		return marshalJSON(map[string]any{"store": "redis", "op": "set", "key": key, "ttl_seconds": int(ttl.Seconds())}), false
	case "delete", "del":
		if err := mgr.Delete(ctx, key); err != nil {
			return marshalJSON(map[string]any{"error": err.Error(), "store": "redis"}), true
		}
		return marshalJSON(map[string]any{"store": "redis", "op": "delete", "key": key}), false
	default:
		return marshalJSON(map[string]any{"error": "unknown redis_write op: " + op, "allowed": []string{"set", "delete"}}), true
	}
}
