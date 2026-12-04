package pickup

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// ==================== 日程事件（events） ====================
// 与「待办」分离：待办是 Markdown 复选框（行内 @时间），日程是独立条目
// （如「周五 15:00 项目评审」这类不含勾选语义的安排），两者在日历上合并展示。

// EventItem 日程条目
type EventItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Date      string `json:"date"`     // YYYY-MM-DD
	Time      string `json:"time"`     // HH:MM，空 = 全天
	EndTime   string `json:"end_time"` // HH:MM，空 = 未指定
	Note      string `json:"note"`     // 备注
	NoteID    string `json:"note_id"`  // 关联笔记（可空）
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// normalizeEventDate 校验并归一化日期（只接受 YYYY-MM-DD）
func normalizeEventDate(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("日期不能为空")
	}
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		return "", fmt.Errorf("日期格式应为 YYYY-MM-DD：%s", s)
	}
	return t.Format("2006-01-02"), nil
}

// normalizeEventTime 校验并归一化时间（空串=全天；HH:MM 或 HH:MM:SS）
func normalizeEventTime(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	for _, layout := range []string{"15:04", "15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.Format("15:04"), nil
		}
	}
	return "", fmt.Errorf("时间格式应为 HH:MM：%s", s)
}

// EventList 按日期区间查询日程（from/to 均为 YYYY-MM-DD，空表示不限）
func (st *NotesStore) EventList(from, to string) ([]*EventItem, error) {
	st.mu.Lock()
	defer st.mu.Unlock()

	query := `SELECT id,title,date,time,end_time,note,note_id,created_at,updated_at FROM events`
	var (
		conds []string
		args  []interface{}
	)
	if from != "" {
		conds = append(conds, "date >= ?")
		args = append(args, from)
	}
	if to != "" {
		conds = append(conds, "date <= ?")
		args = append(args, to)
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY date ASC, time ASC, created_at ASC"

	rows, err := st.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*EventItem
	for rows.Next() {
		var e EventItem
		if err := rows.Scan(&e.ID, &e.Title, &e.Date, &e.Time, &e.EndTime,
			&e.Note, &e.NoteID, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}

// EventGet 按 ID 读取日程
func (st *NotesStore) EventGet(id string) (*EventItem, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.eventGetLocked(id)
}

func (st *NotesStore) eventGetLocked(id string) (*EventItem, error) {
	var e EventItem
	err := st.db.QueryRow(`SELECT id,title,date,time,end_time,note,note_id,created_at,updated_at
		FROM events WHERE id=?`, id).Scan(&e.ID, &e.Title, &e.Date, &e.Time, &e.EndTime,
		&e.Note, &e.NoteID, &e.CreatedAt, &e.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("日程不存在")
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// EventCreate 新建日程（标题与日期必填）
func (st *NotesStore) EventCreate(title, date, tm, endTime, note, noteID string) (*EventItem, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("日程标题不能为空")
	}
	d, err := normalizeEventDate(date)
	if err != nil {
		return nil, err
	}
	tm, err = normalizeEventTime(tm)
	if err != nil {
		return nil, err
	}
	endTime, err = normalizeEventTime(endTime)
	if err != nil {
		return nil, err
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	id := newNoteID()
	now := time.Now().Format(time.RFC3339)
	if _, err := st.db.Exec(`INSERT INTO events(id,title,date,time,end_time,note,note_id,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, id, title, d, tm, endTime, note, noteID, now, now); err != nil {
		return nil, err
	}
	return st.eventGetLocked(id)
}

// EventUpdate 更新日程（空字符串表示清空可选字段，日期/标题不可为空）
func (st *NotesStore) EventUpdate(id, title, date, tm, endTime, note, noteID string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return fmt.Errorf("日程标题不能为空")
	}
	d, err := normalizeEventDate(date)
	if err != nil {
		return err
	}
	tm, err = normalizeEventTime(tm)
	if err != nil {
		return err
	}
	endTime, err = normalizeEventTime(endTime)
	if err != nil {
		return err
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	res, err := st.db.Exec(`UPDATE events SET title=?,date=?,time=?,end_time=?,note=?,note_id=?,updated_at=? WHERE id=?`,
		title, d, tm, endTime, note, noteID, time.Now().Format(time.RFC3339), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("日程不存在")
	}
	return nil
}

// EventDelete 删除日程
func (st *NotesStore) EventDelete(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	res, err := st.db.Exec(`DELETE FROM events WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("日程不存在")
	}
	return nil
}

// ==================== 绑定层 ====================

// NotesEventList 查询日期区间内的日程（供待办日历使用）
func (s *HostService) NotesEventList(from, to string) ([]*EventItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.EventList(strings.TrimSpace(from), strings.TrimSpace(to))
}

// NotesEventCreate 新建日程
func (s *HostService) NotesEventCreate(title, date, tm, endTime, note, noteID string) (*EventItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	item, err := st.EventCreate(title, date, tm, endTime, note, noteID)
	if err != nil {
		return nil, err
	}
	s.rt.logInfof("[Notes] Event created %s (%s %s)", item.ID, item.Date, item.Time)
	return item, nil
}

// NotesEventUpdate 更新日程
func (s *HostService) NotesEventUpdate(id, title, date, tm, endTime, note, noteID string) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	return st.EventUpdate(id, title, date, tm, endTime, note, noteID)
}

// NotesEventDelete 删除日程
func (s *HostService) NotesEventDelete(id string) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	return st.EventDelete(id)
}
