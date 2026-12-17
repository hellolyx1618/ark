package chat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"ark/internal/config"
)

// turnSnapshotLogMu 串行化快照追加，避免多个轮次同时写同一个文件时交错。
var turnSnapshotLogMu sync.Mutex

// logTurnIfDone 在一轮进入终态时把 TurnSnapshot 追加到
// ~/.myark/sessions/<sessionID>.jsonl。草稿会话没有 sessionID，不写。
func (m *Model) logTurnIfDone(s *Session, turn *Turn) {
	if s == nil || turn == nil || s.ID == draftSessionID {
		return
	}
	if turn.Status.Peek() == TurnRunning {
		return
	}
	rt := m.runtimeFor(s)
	trt := rt.turnRt[turn.ID]
	if trt == nil || trt.logged {
		return
	}
	trt.logged = true
	writeTurnSnapshot(s.ID, turn.ToSnapshot())
}

func writeTurnSnapshot(sessionID string, snap TurnSnapshot) {
	if sessionID == "" || sessionID == "." || sessionID == ".." || filepath.Base(sessionID) != sessionID {
		return
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	data = append(data, '\n')

	dir, err := config.DataDir()
	if err != nil {
		return
	}
	sessionsDir := filepath.Join(dir, "sessions")

	turnSnapshotLogMu.Lock()
	defer turnSnapshotLogMu.Unlock()
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(sessionsDir, sessionID+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(data)
}
