-- Ark 媒体库 schema。
-- 全部语句可重复执行，Open 时整体执行一次；开发阶段不做旧库迁移，结构变化直接重建本地库。
--
-- 时间列约定：一律存 UTC 毫秒时间戳（INTEGER，Unix epoch milliseconds）。
-- SQLite 的 TIMESTAMP 只是文本，没有时区，和 Go 的 time.Time 混用会写出
-- 多种格式；统一成整数后可以直接比较大小、排序，也不受进程时区影响。
-- 默认值只是兜底，单位与 Go 侧 utils.ToMillis 一致。

-- ---------------------------------------------------------------------------
-- 来源主表与向量
-- ---------------------------------------------------------------------------

-- 照片来源主表：一张照片一条记录
CREATE TABLE IF NOT EXISTS source_photos (
  id              INTEGER PRIMARY KEY,
  origin_path     TEXT,                 -- 原始文件路径
  ts_start        INTEGER,              -- 拍摄时间：UTC 毫秒时间戳（EXIF / 文件 mtime）
  latitude        REAL,
  longitude       REAL,
  place_name      TEXT,                 -- 逆地理编码结果（带本地缓存）
  caption         TEXT,                 -- VLM 画面摘要
  ocr_text        TEXT,                 -- 照片内文字（票据、路牌）
  tags            TEXT,                 -- JSON 数组：场景标签
  caption_model   TEXT,                 -- 生成描述的模型
  import_task_id  TEXT,                 -- 来源导入任务
  import_item_id  INTEGER,              -- 来源导入任务明细
  created_at      INTEGER DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
  updated_at      INTEGER
);
CREATE INDEX IF NOT EXISTS idx_source_photos_ts ON source_photos(ts_start);
CREATE INDEX IF NOT EXISTS idx_source_photos_geo ON source_photos(latitude, longitude);

-- 照片的轻量状态：收藏与最近删除。单独成表，已有本地库执行 schema 时也能补上这张表，
-- 不需要改 source_photos 的列。时间仍存 UTC 毫秒；NULL 表示未收藏 / 未删除。
CREATE TABLE IF NOT EXISTS photo_flags (
  photo_id    INTEGER PRIMARY KEY REFERENCES source_photos(id) ON DELETE CASCADE,
  favorite_at INTEGER,
  deleted_at  INTEGER
);
CREATE INDEX IF NOT EXISTS idx_photo_flags_deleted ON photo_flags(deleted_at);

-- 视频来源主表：一个视频一条记录，关键帧与音轨转写落在同一行。
CREATE TABLE IF NOT EXISTS source_videos (
  id              INTEGER PRIMARY KEY,
  origin_path     TEXT,                 -- 原始文件路径
  ts_start        INTEGER,              -- 拍摄时间：UTC 毫秒时间戳（EXIF / 文件 mtime）
  duration        REAL,                 -- 时长（秒）
  latitude        REAL,
  longitude       REAL,
  place_name      TEXT,                 -- 逆地理编码结果（带本地缓存）
  caption         TEXT,                 -- 关键帧画面摘要合并
  frames_json     TEXT,                 -- JSON 数组：{ts, caption}
  ocr_text        TEXT,                 -- 关键帧 OCR 合并
  transcript      TEXT,                 -- 音轨转写（带时间戳）
  tags            TEXT,                 -- JSON 数组：场景标签
  caption_model   TEXT,                 -- 视觉理解模型
  asr_model       TEXT,                 -- 语音识别模型
  import_task_id  TEXT,                 -- 来源导入任务
  import_item_id  INTEGER,              -- 来源导入任务明细
  created_at      INTEGER DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
  updated_at      INTEGER
);
CREATE INDEX IF NOT EXISTS idx_source_videos_ts ON source_videos(ts_start);
CREATE INDEX IF NOT EXISTS idx_source_videos_geo ON source_videos(latitude, longitude);

-- 向量表（sqlite-vec 虚表）。维度 1024 对应锁定的 Qwen3-Embedding-0.6B-4bit-DWQ。
-- 【扩展位，P1/P2】多模态向量（source_photo_vec_mm / source_video_vec_mm）后续再加。
CREATE VIRTUAL TABLE IF NOT EXISTS source_photo_vec USING vec0(
  photo_id   INTEGER PRIMARY KEY,
  embedding FLOAT[1024]
);
CREATE VIRTUAL TABLE IF NOT EXISTS source_video_vec USING vec0(
  video_id   INTEGER PRIMARY KEY,
  embedding FLOAT[1024]
);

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
  created_at    INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
  started_at    INTEGER,
  finished_at   INTEGER,
  updated_at    INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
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
  photo_id       INTEGER REFERENCES source_photos(id),
  video_id       INTEGER REFERENCES source_videos(id),
  created_at     INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
  updated_at     INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
  UNIQUE (task_id, path)
);
CREATE INDEX IF NOT EXISTS idx_import_task_items_task ON import_task_items(task_id, state);

-- ---------------------------------------------------------------------------
-- 人物与人脸
-- ---------------------------------------------------------------------------

-- 人物：insightface 聚类自动生成，用户改名。
CREATE TABLE IF NOT EXISTS people (
  id           INTEGER PRIMARY KEY,
  name         TEXT,                  -- 默认 "人物 A"，用户可改 "妈妈"
  face_count   INTEGER DEFAULT 0,
  ignored      INTEGER DEFAULT 0,     -- 用户忽略的路人，不进入人物页与筛选器
  created_at   INTEGER DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
  updated_at   INTEGER
);

-- 人脸：保存 insightface 的 512 维向量，聚类后回填 person_id。
-- photo_id / video_id 二选一：同一条人脸记录只来自照片或视频。
CREATE TABLE IF NOT EXISTS people_faces (
  id           INTEGER PRIMARY KEY,
  photo_id     INTEGER REFERENCES source_photos(id) ON DELETE CASCADE,
  video_id     INTEGER REFERENCES source_videos(id) ON DELETE CASCADE,
  frame_ts     REAL,                  -- 视频帧时间戳（秒）；照片为 NULL
  person_id    INTEGER REFERENCES people(id) ON DELETE SET NULL,
  embedding    BLOB NOT NULL,         -- 512 个 float32，小端序
  embedding_model_version TEXT NOT NULL, -- 人脸模型版本；聚类时禁止混用
  box_x        INTEGER NOT NULL,
  box_y        INTEGER NOT NULL,
  box_w        INTEGER NOT NULL,
  box_h        INTEGER NOT NULL,
  created_at   INTEGER DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
  CHECK ((photo_id IS NOT NULL) <> (video_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_people_faces_photo ON people_faces(photo_id);
CREATE INDEX IF NOT EXISTS idx_people_faces_video ON people_faces(video_id);
CREATE INDEX IF NOT EXISTS idx_people_faces_person ON people_faces(person_id);

-- 来源与人物关联：photo_id / video_id 二选一，当前代码只写照片关系。
CREATE TABLE IF NOT EXISTS source_people (
  id          INTEGER PRIMARY KEY,
  photo_id    INTEGER REFERENCES source_photos(id) ON DELETE CASCADE,
  video_id    INTEGER REFERENCES source_videos(id) ON DELETE CASCADE,
  person_id   INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  from_faces  INTEGER NOT NULL DEFAULT 0, -- 1 表示由人脸聚类自动关联，重聚类时可重建
  CHECK ((photo_id IS NOT NULL) <> (video_id IS NOT NULL)),
  UNIQUE (photo_id, person_id),
  UNIQUE (video_id, person_id)
);
CREATE INDEX IF NOT EXISTS idx_source_people_photo ON source_people(photo_id);
CREATE INDEX IF NOT EXISTS idx_source_people_video ON source_people(video_id);
CREATE INDEX IF NOT EXISTS idx_source_people_person ON source_people(person_id);

-- ---------------------------------------------------------------------------
-- Agent 会话、事件与生成物
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS agent_sessions (
  id          TEXT PRIMARY KEY,
  app_name    TEXT NOT NULL,
  user_id     TEXT NOT NULL,
  title       TEXT NOT NULL DEFAULT '',
  state       TEXT NOT NULL DEFAULT '{}',
  create_time INTEGER NOT NULL,        -- UTC 毫秒时间戳
  update_time INTEGER NOT NULL         -- UTC 毫秒时间戳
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
  timestamp                  INTEGER NOT NULL,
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
-- Ark 是本地单用户助手，app_name/user_id 固定；事件索引只保留有区分度的列。
CREATE INDEX IF NOT EXISTS idx_agent_events_lookup ON agent_events(session_id, timestamp DESC, id DESC);

CREATE TABLE IF NOT EXISTS agent_app_states (
  app_name    TEXT PRIMARY KEY,
  state       TEXT NOT NULL DEFAULT '{}',
  update_time INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS agent_user_states (
  app_name    TEXT NOT NULL,
  user_id     TEXT NOT NULL,
  state       TEXT NOT NULL DEFAULT '{}',
  update_time INTEGER NOT NULL,
  PRIMARY KEY (app_name, user_id)
);

-- agent 工作目录与生成物索引：字节落在 ~/MyArk 的真实文件里，这里只存元数据。
CREATE TABLE IF NOT EXISTS agent_workspaces (
  session_id TEXT PRIMARY KEY,
  dir_name   TEXT NOT NULL,        -- YYYY-MM-DD-HH-MM-SS，冲突时追加 -2 等后缀
  created_at INTEGER NOT NULL
);
-- 会话生成物索引：只记录 Agent 生成或编辑过的真实文件，不记录内容、版本与快照。
-- 用户自己放进会话目录的文件不会自动补入；文件内容始终以磁盘为准。
CREATE TABLE IF NOT EXISTS agent_session_files (
  id          TEXT PRIMARY KEY,
  session_id  TEXT NOT NULL,
  path        TEXT NOT NULL,
  name        TEXT NOT NULL,
  mime_type   TEXT NOT NULL DEFAULT '',
  size        INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  UNIQUE (session_id, path)
);
CREATE INDEX IF NOT EXISTS idx_agent_session_files_session ON agent_session_files(session_id, created_at);

-- ADK 生成物内容快照索引：保存文件路径与版本元数据，内容落在磁盘快照里。
-- 这张表只服务 Agent 的 artifact.Service，不参与会话文件（agent_session_files）UI。
CREATE TABLE IF NOT EXISTS agents_artifacts (
  id              TEXT PRIMARY KEY,
  session_id      TEXT NOT NULL,
  app_name        TEXT NOT NULL,
  user_id         TEXT NOT NULL,
  file_name       TEXT NOT NULL,
  version         INTEGER NOT NULL,
  path            TEXT NOT NULL,
  kind            TEXT NOT NULL,                 -- text | blob
  mime_type       TEXT NOT NULL,
  size            INTEGER NOT NULL,
  sha256          TEXT NOT NULL DEFAULT '',
  custom_metadata TEXT NOT NULL DEFAULT '{}',
  create_time     INTEGER NOT NULL,              -- UTC 毫秒时间戳
  UNIQUE (session_id, file_name, version)
);
CREATE INDEX IF NOT EXISTS idx_agents_artifacts_lookup
  ON agents_artifacts (app_name, user_id, session_id, file_name);

-- ---------------------------------------------------------------------------
-- 设置与密钥（仅存本机）
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS settings (
  key   TEXT PRIMARY KEY,
  value TEXT
);

-- 对话模型连接：每条连接一行，当前连接 ID 存在 settings 的 llm.activeConnection。
CREATE TABLE IF NOT EXISTS llm_connections (
  id             TEXT PRIMARY KEY,
  name           TEXT NOT NULL DEFAULT '',
  provider       TEXT NOT NULL,
  model          TEXT NOT NULL DEFAULT '',
  base_url       TEXT NOT NULL DEFAULT '',
  api_key        TEXT NOT NULL DEFAULT '',
  context_window INTEGER NOT NULL DEFAULT 0,
  sort_order     INTEGER NOT NULL DEFAULT 0
);
