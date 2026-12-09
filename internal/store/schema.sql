-- Ark 记忆库 schema（设计见 docs/design.md §4）。
-- 全部语句幂等（IF NOT EXISTS），Open 时整体执行一次。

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
  created_at    TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  updated_at    TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_memory_items_ts ON memory_items(ts_start);
CREATE INDEX IF NOT EXISTS idx_memory_items_source ON memory_items(source_type);
CREATE INDEX IF NOT EXISTS idx_memory_items_geo ON memory_items(latitude, longitude);

-- 人物（insightface 聚类自动生成，用户改名）
CREATE TABLE IF NOT EXISTS persons (
  id           INTEGER PRIMARY KEY,
  name         TEXT,                  -- 默认 "人物 A"，用户可改 "妈妈"
  face_count   INTEGER DEFAULT 0
);

CREATE TABLE IF NOT EXISTS memory_item_people (
  item_id   INTEGER REFERENCES memory_items(id),
  person_id INTEGER REFERENCES persons(id),
  PRIMARY KEY (item_id, person_id)
);

-- 向量表（sqlite-vec 虚表）。维度 1024 对应锁定的 Qwen3-Embedding-0.6B-4bit-DWQ。
-- 【扩展位，P1/P2】多模态向量 memory_vec_mm 的说明见 docs/design.md §4。
CREATE VIRTUAL TABLE IF NOT EXISTS memory_vec USING vec0(
  item_id   INTEGER PRIMARY KEY,
  embedding FLOAT[1024]
);

-- 对话历史
CREATE TABLE IF NOT EXISTS conversations (
  id         INTEGER PRIMARY KEY,
  title      TEXT,
  created_at TIMESTAMP
);

CREATE TABLE IF NOT EXISTS messages (
  id          INTEGER PRIMARY KEY,
  conv_id     INTEGER REFERENCES conversations(id),
  role        TEXT,                 -- user | assistant | tool
  content     TEXT,
  tool_calls  TEXT,                 -- JSON：本轮的工具调用与结果
  created_at  TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_messages_conv ON messages(conv_id);

-- 设置与密钥（仅存本机）
CREATE TABLE IF NOT EXISTS settings (
  key   TEXT PRIMARY KEY,
  value TEXT
);
