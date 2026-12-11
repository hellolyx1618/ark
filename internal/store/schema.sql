-- Ark 记忆库 schema（设计见 docs/design.md §4）。
-- 全部语句可重复执行，Open 时整体执行一次；索引先 DROP 再 CREATE 以应用最新定义。

-- 记忆条目：所有数据源加工后的统一沉淀
CREATE TABLE IF NOT EXISTS memory_items (
  id            INTEGER PRIMARY KEY,
  source_type   TEXT NOT NULL,        -- photo | video | diary | trajectory | wechat_post | chat | bill
  origin_path   TEXT,                 -- 原始文件路径（照片/视频/日记文件）
  ts_start      TIMESTAMP,            -- 记忆发生时间（EXIF / 文件 mtime / 日记日期）
  ts_end        TIMESTAMP,            -- 视频类有时长；单点记忆可空
  latitude      REAL, longitude REAL,
  place_name    TEXT,                 -- 逆地理编码结果（带本地缓存）
  caption       TEXT,                 -- VLM 画面摘要 / 日记摘要
  transcript    TEXT,                 -- 视频音轨转写（带时间戳分段）
  text_content  TEXT,                 -- 日记/朋友圈/聊天原文
  ocr_text      TEXT,                 -- 照片内文字（票据、路牌）
  tags          TEXT,                 -- JSON 数组：场景标签
  caption_model TEXT,                 -- 记录生成描述的模型（换模型后可选重跑）
  import_task_id  TEXT,               -- 来源导入任务（任务化导入后填写）
  import_item_id  INTEGER,            -- 来源导入任务明细（任务化导入后填写）
  created_at    TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  updated_at    TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_memory_items_ts ON memory_items(ts_start);
CREATE INDEX IF NOT EXISTS idx_memory_items_source ON memory_items(source_type);
CREATE INDEX IF NOT EXISTS idx_memory_items_geo ON memory_items(latitude, longitude);

-- 导入任务：一次手动或 Agent 创建的可追踪导入。
CREATE TABLE IF NOT EXISTS import_tasks (
  id            TEXT PRIMARY KEY,
  title         TEXT NOT NULL,
  source_kind   TEXT NOT NULL,        -- manual | agent
  source_ref    TEXT,                 -- agent 场景下的 session_id / tool_call_id
  paths_json    TEXT NOT NULL,        -- JSON 数组：规范化后的绝对路径
  status        TEXT NOT NULL,        -- queued|running|paused|succeeded|partial|failed|canceled
  total         INTEGER NOT NULL DEFAULT 0,
  done          INTEGER NOT NULL DEFAULT 0,
  success       INTEGER NOT NULL DEFAULT 0,
  failed        INTEGER NOT NULL DEFAULT 0,
  skipped       INTEGER NOT NULL DEFAULT 0,
  current_path  TEXT,
  options_json  TEXT NOT NULL DEFAULT '{}',
  error         TEXT,
  hidden        INTEGER NOT NULL DEFAULT 0,
  created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  started_at    TIMESTAMP,
  finished_at   TIMESTAMP,
  updated_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_import_tasks_status ON import_tasks(status, created_at);
CREATE INDEX IF NOT EXISTS idx_import_tasks_source ON import_tasks(source_kind, created_at);

-- 导入任务明细：一个文件在同一任务里只占一行，重试只改状态。
CREATE TABLE IF NOT EXISTS import_task_items (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id        TEXT NOT NULL REFERENCES import_tasks(id) ON DELETE CASCADE,
  path           TEXT NOT NULL,
  state          TEXT NOT NULL,       -- pending|running|succeeded|failed|skipped|canceled
  stage          TEXT,
  error          TEXT,
  retry_count    INTEGER NOT NULL DEFAULT 0,
  memory_item_id INTEGER REFERENCES memory_items(id),
  created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (task_id, path)
);
CREATE INDEX IF NOT EXISTS idx_import_task_items_task ON import_task_items(task_id, state);

-- 人物（insightface 聚类自动生成，用户改名）
CREATE TABLE IF NOT EXISTS person_profiles (
  id           INTEGER PRIMARY KEY,
  name         TEXT,                  -- 默认 "人物 A"，用户可改 "妈妈"
  face_count   INTEGER DEFAULT 0,
  ignored      INTEGER DEFAULT 0,     -- 用户忽略的路人，不进入人物页与筛选器
  created_at   TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  updated_at   TIMESTAMP
);

CREATE TABLE IF NOT EXISTS memory_item_people (
  item_id    INTEGER REFERENCES memory_items(id),
  person_id  INTEGER REFERENCES person_profiles(id),
  from_faces INTEGER NOT NULL DEFAULT 0, -- 1 表示由人脸聚类自动关联，重聚类时可重建
  PRIMARY KEY (item_id, person_id)
);

-- 人脸：每张脸保存 insightface 的 512 维向量，聚类后回填 person_id。
CREATE TABLE IF NOT EXISTS person_faces (
  id         INTEGER PRIMARY KEY,
  item_id    INTEGER NOT NULL REFERENCES memory_items(id) ON DELETE CASCADE,
  person_id  INTEGER REFERENCES person_profiles(id) ON DELETE SET NULL,
  embedding  BLOB NOT NULL,       -- 512 个 float32，小端序
  embedding_model_version TEXT NOT NULL, -- 人脸模型版本；聚类时禁止混用
  box_x      INTEGER NOT NULL,
  box_y      INTEGER NOT NULL,
  box_w      INTEGER NOT NULL,
  box_h      INTEGER NOT NULL,
  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_person_faces_item ON person_faces(item_id);
CREATE INDEX IF NOT EXISTS idx_person_faces_person ON person_faces(person_id);

-- 向量表（sqlite-vec 虚表）。维度 1024 对应锁定的 Qwen3-Embedding-0.6B-4bit-DWQ。
-- 【扩展位，P1/P2】多模态向量 memory_vec_mm 的说明见 docs/design.md §4。
CREATE VIRTUAL TABLE IF NOT EXISTS memory_vec USING vec0(
  item_id   INTEGER PRIMARY KEY,
  embedding FLOAT[1024]
);

CREATE TABLE IF NOT EXISTS agent_sessions (
  id          TEXT PRIMARY KEY,
  app_name    TEXT NOT NULL,
  user_id     TEXT NOT NULL,
  title       TEXT NOT NULL DEFAULT '',
  state       TEXT NOT NULL DEFAULT '{}',
  create_time TIMESTAMP NOT NULL,
  update_time TIMESTAMP NOT NULL
);

-- 事件表：id 是 UUIDv7 主键；content_text 是 Ark 的唯一扩展列，作为消息列表的正文投影。
-- 标准列对齐本地 adk-go session/database 的 storageEvent；级联删除由代码显式处理。
CREATE TABLE IF NOT EXISTS agent_events (
  id                         TEXT PRIMARY KEY,
  app_name                   TEXT NOT NULL,
  user_id                    TEXT NOT NULL,
  session_id                 TEXT NOT NULL,
  invocation_id              TEXT NOT NULL DEFAULT '',
  author                     TEXT NOT NULL DEFAULT '',
  actions                    BLOB NOT NULL,
  long_running_tool_ids_json TEXT,
  routes_json                TEXT,
  output_json                TEXT,
  node_info_json             TEXT,
  requested_input_json       TEXT,
  branch                     TEXT,
  isolation_scope            TEXT,
  timestamp                  TIMESTAMP NOT NULL,
  content                    TEXT,
  grounding_metadata         TEXT,
  custom_metadata            TEXT,
  usage_metadata             TEXT,
  citation_metadata          TEXT,
  input_transcription        TEXT,
  output_transcription       TEXT,
  cache_metadata             TEXT,
  partial                    NUMERIC NOT NULL DEFAULT 0,
  turn_complete              NUMERIC NOT NULL DEFAULT 0,
  error_code                 TEXT,
  error_message              TEXT,
  interrupted                NUMERIC NOT NULL DEFAULT 0,
  content_text               TEXT NOT NULL DEFAULT ''
);
-- 索引定义可更新：旧库同名索引先删再建，避免 IF NOT EXISTS 保留旧定义。
DROP INDEX IF EXISTS idx_agent_sessions_update;
DROP INDEX IF EXISTS idx_agent_events_lookup;
-- Ark 是本地单用户助手，app_name/user_id 固定；事件索引只保留有区分度的列。
CREATE INDEX IF NOT EXISTS idx_agent_events_lookup ON agent_events(session_id, timestamp DESC, id DESC);

CREATE TABLE IF NOT EXISTS agent_app_states (
  app_name    TEXT PRIMARY KEY,
  state       TEXT NOT NULL DEFAULT '{}',
  update_time TIMESTAMP NOT NULL
);

CREATE TABLE IF NOT EXISTS agent_user_states (
  app_name    TEXT NOT NULL,
  user_id     TEXT NOT NULL,
  state       TEXT NOT NULL DEFAULT '{}',
  update_time TIMESTAMP NOT NULL,
  PRIMARY KEY (app_name, user_id)
);

-- agent 工作目录与生成物索引：字节落在 ~/MyArk 的真实文件里，这里只存元数据。
CREATE TABLE IF NOT EXISTS agent_workspaces (
  session_id TEXT PRIMARY KEY,
  dir_name   TEXT NOT NULL,        -- YYYY-MM-DD-HH-MM-SS，冲突时追加 -2 等后缀
  created_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS agent_artifacts (
  app_name        TEXT NOT NULL,
  user_id         TEXT NOT NULL,
  session_id      TEXT NOT NULL,
  file_name       TEXT NOT NULL,
  version         INTEGER NOT NULL,
  storage_path    TEXT NOT NULL,   -- 相对工作区根目录；会话文件通常等于 file_name
  kind            TEXT NOT NULL,   -- text | blob
  mime_type       TEXT NOT NULL,
  size            INTEGER NOT NULL,
  sha256          TEXT NOT NULL DEFAULT '',
  custom_metadata TEXT NOT NULL DEFAULT '{}',
  create_time     TIMESTAMP NOT NULL,
  PRIMARY KEY (app_name, user_id, session_id, file_name, version)
);
DROP INDEX IF EXISTS idx_agent_artifacts_lookup;
CREATE INDEX IF NOT EXISTS idx_agent_artifacts_lookup
  ON agent_artifacts(session_id, file_name, version DESC);

-- 设置与密钥（仅存本机）
CREATE TABLE IF NOT EXISTS settings (
  key   TEXT PRIMARY KEY,
  value TEXT
);
