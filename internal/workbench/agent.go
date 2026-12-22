package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const agentSchema = `
CREATE TABLE IF NOT EXISTS agent_threads(id INTEGER PRIMARY KEY AUTOINCREMENT,owner INTEGER NOT NULL,title TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS agent_scopes(thread INTEGER PRIMARY KEY REFERENCES agent_threads(id), body BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS agent_turns(id INTEGER PRIMARY KEY,thread INTEGER NOT NULL REFERENCES agent_threads(id),question TEXT NOT NULL,answer TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS agent_turn_cards(turn INTEGER PRIMARY KEY REFERENCES agent_turns(id) ON DELETE CASCADE,body BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS agent_history ON agent_turns(thread,id);
CREATE TABLE IF NOT EXISTS agent_memories(id INTEGER PRIMARY KEY AUTOINCREMENT,owner INTEGER NOT NULL,kind TEXT NOT NULL,body TEXT NOT NULL,source TEXT NOT NULL,updated TEXT DEFAULT CURRENT_TIMESTAMP);
`

type agentInput struct {
	filters                                                    agentOptionFilters
	ticker                                                     string
	period                                                     agentPeriod
	Charts                                                     []agentChartItem
	Position                                                   int
	Target                                                     string
	decision                                                   *agentDecision
	Scope                                                      *agentRange
	Op, Question, Answer, Kind, Body, Account, Selected, Today string
	Thread, ID                                                 int64
	Consent                                                    bool
	Page                                                       json.RawMessage
}
type agentItem struct {
	Usage      string
	ID         int64
	Kind, Body string
}
type agentTurn struct {
	ID               int64
	Question, Answer string
	Charts           []agentChartItem
}
type agentSavedTurn struct{ Thread, ID int64 }

func (s *service) agentAPI(w http.ResponseWriter, r *http.Request) {
	owner, _ := r.Context().Value(researchOwner{}).(int64)
	if owner <= 0 {
		writeError(w, 403, "请先登录")
		return
	}
	if r.Method != "POST" {
		methodNotAllowed(w, "POST")
		return
	}
	var in agentInput
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in) != nil {
		writeError(w, 400, "请求无效")
		return
	}
	ctx := r.Context()
	if in.Thread != 0 {
		var id int64
		if s.db.QueryRowContext(ctx, "SELECT id FROM agent_threads WHERE id=? AND owner=?", in.Thread, owner).Scan(&id) != nil {
			writeError(w, 404, "未找到会话")
			return
		}
	}
	in.Question = strings.TrimSpace(in.Question)
	in.Body = strings.TrimSpace(in.Body)
	var result any
	var err error
	switch in.Op {
	case "state":
		var threads, memories []agentItem
		var turns []agentTurn
		threads, err = s.agentItems(ctx, owner, false)
		if err == nil {
			memories, err = s.agentItems(ctx, owner, true)
		}
		if err == nil {
			turns, err = s.agentHistory(ctx, in.Thread, 100)
		}
		result = map[string]any{"threads": threads, "memories": memories, "turns": turns}
	case "save", "delete":
		if in.Op == "delete" && in.ID == 0 {
			writeError(w, 400, "缺少记忆编号")
			return
		}
		if in.Op == "save" && (in.Body == "" || len(in.Body) > 3000 || !(in.Kind == "理念" || in.Kind == "规则" || in.Kind == "经验" || in.Kind == "偏好")) {
			writeError(w, 400, "请检查记忆分类和长度")
			return
		}
		var res sql.Result
		if in.Op == "delete" {
			res, err = s.db.ExecContext(ctx, "DELETE FROM agent_memories WHERE owner=? AND id=?", owner, in.ID)
		} else if in.ID != 0 {
			res, err = s.db.ExecContext(ctx, "UPDATE agent_memories SET kind=?,body=?,updated=strftime('%Y-%m-%d %H:%M:%f','now'),source='编辑' WHERE owner=? AND id=?", in.Kind, in.Body, owner, in.ID)
		} else {
			res, err = s.db.ExecContext(ctx, "INSERT INTO agent_memories(owner,kind,body,source,updated) VALUES(?,?,?,'用户确认',strftime('%Y-%m-%d %H:%M:%f','now'))", owner, in.Kind, in.Body)
		}
		if err == nil {
			if n, _ := res.RowsAffected(); n != 1 {
				writeError(w, 404, "记忆不存在")
				return
			}
		}
	case "card":
		result, err = s.openAgentCard(ctx, owner, in)
		if err != nil {
			writeError(w, 422, err.Error())
			return
		}
	case "append":
		if !validAgentCards(in) {
			writeError(w, 400, "交易卡片无效")
			return
		}
		if in.Question == "" || len(in.Question) > 8000 || in.Answer == "" {
			writeError(w, 400, "消息无效")
			return
		}
		var saved agentSavedTurn
		saved, err = s.appendAgentTurn(ctx, owner, in)
		result = saved.Thread
		if len(in.Charts) > 0 {
			result = saved
		}
	case "ask":
		if in.Question == "" || len(in.Question) > 8000 {
			writeError(w, 400, "请确认模型使用范围并填写问题")
			return
		}
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(105 * time.Second))
		timed, cancel := context.WithTimeout(ctx, 100*time.Second)
		defer cancel()
		in.Scope = nil
		if in.Thread != 0 {
			var raw []byte
			if e := s.db.QueryRowContext(ctx, "SELECT body FROM agent_scopes WHERE thread=?", in.Thread).Scan(&raw); e == nil {
				json.Unmarshal(raw, &in.Scope)
			} else if e != sql.ErrNoRows {
				writeError(w, 500, "读取范围失败")
				return
			}
		}
		result, err = s.askAgent(timed, owner, in)
		if err != nil {
			writeError(w, 422, err.Error())
			return
		}
	default:
		writeError(w, 400, "不支持此操作")
		return
	}
	if err != nil {
		writeError(w, 500, "本地存储失败，请重试")
		return
	}
	writeJSON(w, 200, result)
}

func (s *service) appendAgentTurn(ctx context.Context, owner int64, in agentInput) (agentSavedTurn, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return agentSavedTurn{}, err
	}
	defer tx.Rollback()
	if in.Thread == 0 {
		title := []rune(in.Question)
		res, e := tx.ExecContext(ctx, "INSERT INTO agent_threads(owner,title) VALUES(?,?)", owner, string(title[:min(len(title), 36)]))
		if e != nil {
			return agentSavedTurn{}, e
		}
		in.Thread, err = res.LastInsertId()
		if err != nil {
			return agentSavedTurn{}, err
		}
	}
	res, err := tx.ExecContext(ctx, "INSERT INTO agent_turns(thread,question,answer) VALUES(?,?,?)", in.Thread, in.Question, in.Answer)
	if err != nil {
		return agentSavedTurn{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return agentSavedTurn{}, err
	}
	if len(in.Charts) > 0 {
		body, e := json.Marshal(savedAgentCards{Account: in.Scope.Account, Items: in.Charts})
		if e != nil {
			return agentSavedTurn{}, e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO agent_turn_cards(turn,body) VALUES(?,?)", id, body); e != nil {
			return agentSavedTurn{}, e
		}
	}
	if in.Scope != nil {
		raw, _ := json.Marshal(in.Scope)
		if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO agent_scopes(thread,body) VALUES(?,?)", in.Thread, raw); err != nil {
			return agentSavedTurn{}, err
		}
	}
	return agentSavedTurn{Thread: in.Thread, ID: id}, tx.Commit()
}
func (s *service) agentItems(ctx context.Context, owner int64, memory bool) ([]agentItem, error) {
	query := "SELECT id,'',title FROM agent_threads WHERE owner=? ORDER BY id DESC"
	if memory {
		query = "SELECT id,kind,body FROM agent_memories WHERE owner=? ORDER BY updated DESC,id DESC"
	}
	rows, err := s.db.QueryContext(ctx, query, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []agentItem{}
	for rows.Next() {
		var v agentItem
		if err := rows.Scan(&v.ID, &v.Kind, &v.Body); err != nil {
			return nil, err
		}
		if memory {
			v.Usage = "认知记忆"
			if setting := memorySetting(v); setting.Key != "" {
				v.Usage = "工具偏好 · " + setting.Label
			}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *service) agentHistory(ctx context.Context, id int64, limit int) ([]agentTurn, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT t.id,t.question,t.answer,c.body FROM (SELECT * FROM agent_turns WHERE thread=? ORDER BY id DESC LIMIT ?) t LEFT JOIN agent_turn_cards c ON t.id=c.turn ORDER BY t.id", id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []agentTurn{}
	for rows.Next() {
		var t agentTurn
		var raw []byte
		if err := rows.Scan(&t.ID, &t.Question, &t.Answer, &raw); err != nil {
			return nil, err
		}
		var cards savedAgentCards
		if len(raw) > 0 && json.Unmarshal(raw, &cards) == nil {
			t.Charts = cards.Items
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
