package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrThread        = errors.New("未找到会话")
	ErrScope         = errors.New("读取范围失败")
	ErrCards         = errors.New("交易卡片无效")
	ErrMessage       = errors.New("消息无效")
	ErrMemoryID      = errors.New("缺少记忆编号")
	ErrMemory        = errors.New("请检查记忆分类和长度")
	ErrMissingMemory = errors.New("记忆不存在")
)

type savedScope struct {
	Version   int
	Selection *Scope
}

type storedConversation struct {
	db    *sql.DB
	owner int64
}

func (s *storedConversation) OwnsThread(ctx context.Context, id int64) bool {
	var found int64
	return s.db.QueryRowContext(ctx, "SELECT id FROM agent_threads WHERE id=? AND owner=?", id, s.owner).Scan(&found) == nil
}

func (s *storedConversation) SavedScope(ctx context.Context, thread int64) (*Scope, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, "SELECT a.body FROM agent_threads h LEFT JOIN agent_scopes a ON h.id=a.thread WHERE h.id=? AND h.owner=?", thread, s.owner).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrThread
	}
	if err != nil {
		return nil, ErrScope
	}
	if raw == nil {
		return nil, nil
	}
	var v savedScope
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, ErrScope
	}
	if v.Version == 2 && v.Selection != nil {
		return v.Selection, nil
	}
	if v.Version != 0 {
		return nil, ErrScope
	}
	var scope *Scope
	if err := json.Unmarshal(raw, &scope); err != nil {
		return nil, ErrScope
	}
	return scope, nil
}

type State struct {
	Threads  []Item `json:"threads"`
	Memories []Item `json:"memories"`
	Turns    []Turn `json:"turns"`
}

func (s *Service) State(ctx context.Context, thread int64) (State, error) {
	var out State
	var err error
	out.Threads, err = s.items(ctx, false)
	if err == nil {
		out.Memories, err = s.items(ctx, true)
	}
	if err == nil {
		out.Turns, err = s.History(ctx, thread, 100)
	}
	return out, err
}

func (s *Service) ChangeMemory(ctx context.Context, in Input) error {
	if in.Op == "delete" {
		if in.ID == 0 {
			return ErrMemoryID
		}
	} else if in.Op != "save" || in.Body == "" || len(in.Body) > 3000 || !(in.Kind == "理念" || in.Kind == "规则" || in.Kind == "经验" || in.Kind == "偏好") {
		return ErrMemory
	}
	return s.changeMemory(ctx, in)
}

func (s *storedConversation) changeMemory(ctx context.Context, in Input) error {
	var err error
	updated := time.Now().UTC().Format("2006-01-02 15:04:05.000000")
	var res sql.Result
	if in.Op == "delete" {
		res, err = s.db.ExecContext(ctx, "DELETE FROM agent_memories WHERE owner=? AND id=?", s.owner, in.ID)
	} else if in.ID != 0 {
		res, err = s.db.ExecContext(ctx, "UPDATE agent_memories SET kind=?,body=?,updated=?,source='编辑' WHERE owner=? AND id=?", in.Kind, in.Body, updated, s.owner, in.ID)
	} else {
		res, err = s.db.ExecContext(ctx, "INSERT INTO agent_memories(owner,kind,body,source,updated) VALUES(?,?,?,'用户确认',?)", s.owner, in.Kind, in.Body, updated)
	}

	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrMissingMemory
	}
	return nil
}

func (s *Service) Append(ctx context.Context, in Input) (SavedTurn, error) {
	if !ValidCards(in) {
		return SavedTurn{}, ErrCards
	}
	if in.Question == "" || len(in.Question) > 8000 || in.Answer == "" {
		return SavedTurn{}, ErrMessage
	}
	return s.appendTurn(ctx, in)
}

func (s *storedConversation) appendTurn(ctx context.Context, in Input) (SavedTurn, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SavedTurn{}, err
	}
	defer tx.Rollback()
	if in.Thread != 0 {
		var id int64
		if err := tx.QueryRowContext(ctx, "SELECT id FROM agent_threads WHERE id=? AND owner=?", in.Thread, s.owner).Scan(&id); err != nil {
			return SavedTurn{}, err
		}
	}
	if in.Thread == 0 {
		title := []rune(in.Question)
		res, e := tx.ExecContext(ctx, "INSERT INTO agent_threads(owner,title) VALUES(?,?)", s.owner, string(title[:min(len(title), 36)]))
		if e != nil {
			return SavedTurn{}, e
		}
		in.Thread, err = res.LastInsertId()
		if err != nil {
			return SavedTurn{}, err
		}
	}
	res, err := tx.ExecContext(ctx, "INSERT INTO agent_turns(thread,question,answer) VALUES(?,?,?)", in.Thread, in.Question, in.Answer)
	if err != nil {
		return SavedTurn{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return SavedTurn{}, err
	}
	if len(in.Charts) > 0 {
		body, e := json.Marshal(savedCardsFor(in))
		if e != nil {
			return SavedTurn{}, e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO agent_turn_cards(turn,body) VALUES(?,?)", id, body); e != nil {
			return SavedTurn{}, e
		}
	}
	if in.Scope != nil {
		raw, err := json.Marshal(savedScope{2, in.Scope})
		if err != nil {
			return SavedTurn{}, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO agent_scopes(thread,body) VALUES(?,?) AS incoming ON DUPLICATE KEY UPDATE body=incoming.body", in.Thread, raw); err != nil {
			return SavedTurn{}, err
		}
	}
	return SavedTurn{Thread: in.Thread, ID: id}, tx.Commit()
}

func memoryUsage(item Item) string {
	if setting := memorySetting(item); setting.Key != "" {
		return "工具偏好 · " + setting.Label
	}
	return "认知记忆"
}

func (s *storedConversation) items(ctx context.Context, memory bool) ([]Item, error) {
	var rows *sql.Rows
	var err error
	if memory {
		rows, err = s.db.QueryContext(ctx, "SELECT id,kind,body FROM agent_memories WHERE owner=? ORDER BY updated DESC,id DESC", s.owner)
	} else {
		rows, err = s.db.QueryContext(ctx, "SELECT id,'',title FROM agent_threads WHERE owner=? ORDER BY id DESC", s.owner)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var v Item
		if err := rows.Scan(&v.ID, &v.Kind, &v.Body); err != nil {
			return nil, err
		}
		if memory {
			v.Usage = memoryUsage(v)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *storedConversation) History(ctx context.Context, id int64, limit int) ([]Turn, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT t.id,t.question,t.answer,c.body FROM (SELECT a.* FROM agent_turns a JOIN agent_threads h ON h.id=a.thread WHERE a.thread=? AND h.owner=? ORDER BY a.id DESC LIMIT ?) t LEFT JOIN agent_turn_cards c ON t.id=c.turn ORDER BY t.id", id, s.owner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Turn{}
	for rows.Next() {
		var t Turn
		var raw []byte
		if err := rows.Scan(&t.ID, &t.Question, &t.Answer, &raw); err != nil {
			return nil, err
		}
		var cards savedAgentCards
		if len(raw) > 0 && json.Unmarshal(raw, &cards) == nil {
			t.Charts = cards.rows()
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
