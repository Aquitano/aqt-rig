import { DatabaseSync, type StatementSync } from "node:sqlite";

export type Clock = () => number;
export type Statements = (text: string) => StatementSync;
export const jobFields =
  "id, project, task, [commit], pin, worker, state, created, started, finished, exitCode, error, bytes";
export const busy = "('running','publishing','cancelling')";
export const newestFirst = "ORDER BY created DESC, rowid DESC";

const countFinished = (row: "old" | "new", delta: 1 | -1) =>
  `INSERT INTO finished_jobs SELECT ${row}.project, ${delta} WHERE ${row}.finished IS NOT NULL
  ON CONFLICT(project) DO UPDATE SET count=count+excluded.count;
  DELETE FROM finished_jobs WHERE project=${row}.project AND count=0;`;

export function openDatabase(file: string) {
  const db = new DatabaseSync(file);
  db.exec(`
    PRAGMA journal_mode = WAL;
    PRAGMA synchronous = FULL;
    PRAGMA busy_timeout = 3000;
    CREATE TABLE IF NOT EXISTS clients (
      id TEXT, kind TEXT, hash TEXT UNIQUE, PRIMARY KEY (id,kind)
    );
    CREATE TABLE IF NOT EXISTS machines (
      id TEXT PRIMARY KEY, reserved INTEGER DEFAULT 0, seen INTEGER, info TEXT, observed INTEGER, interval INTEGER DEFAULT 3600,
      badge TEXT, rejection TEXT
    );
    CREATE TABLE IF NOT EXISTS inventories (
      id TEXT PRIMARY KEY, inventory TEXT, digest TEXT, error TEXT, agents TEXT
    );
    CREATE TABLE IF NOT EXISTS reports (
      seq INTEGER PRIMARY KEY, id TEXT, event TEXT, body TEXT
    );
    CREATE INDEX IF NOT EXISTS history ON reports (id,seq);
    CREATE TABLE IF NOT EXISTS minute_readings (
      minute INTEGER NOT NULL, id TEXT NOT NULL, n INTEGER NOT NULL,
      read REAL, readN INTEGER NOT NULL, write REAL, writeN INTEGER NOT NULL, busy REAL NOT NULL,
      PRIMARY KEY (minute, id)
    ) WITHOUT ROWID;
    DROP TABLE IF EXISTS readings;
    -- Its own table, because an older hub that a downgrade brings back fills minute_readings by position.
    CREATE TABLE IF NOT EXISTS minute_usage (
      minute INTEGER NOT NULL, id TEXT NOT NULL,
      cpu REAL NOT NULL, cpuN INTEGER NOT NULL, ram REAL NOT NULL, ramN INTEGER NOT NULL,
      PRIMARY KEY (minute, id)
    ) WITHOUT ROWID;
    CREATE TABLE IF NOT EXISTS jobs (
      id TEXT PRIMARY KEY, project TEXT, task TEXT, [commit] TEXT, pin TEXT,
      worker TEXT, state TEXT DEFAULT 'queued', created INTEGER, started INTEGER, finished INTEGER,
      exitCode INTEGER, error TEXT, patch BLOB, bytes INTEGER, log TEXT DEFAULT '', lease INTEGER,
      logSeq INTEGER NOT NULL DEFAULT 0, claimKey TEXT
    );
    CREATE INDEX IF NOT EXISTS by_state ON jobs (state,created);
    -- Linking a queued job must not rewrite its patch.
    CREATE TABLE IF NOT EXISTS job_traces (job TEXT PRIMARY KEY, conversationId TEXT NOT NULL) WITHOUT ROWID;
    CREATE TRIGGER IF NOT EXISTS job_trace_removed AFTER DELETE ON jobs BEGIN DELETE FROM job_traces WHERE job=old.id; END;
    CREATE TABLE IF NOT EXISTS changes (repo TEXT, number INTEGER, body TEXT, PRIMARY KEY(repo,number));
  `);
  // Triggers keep the finished count of each project, so a dashboard poll never counts the whole history.
  db.exec(`
    CREATE INDEX IF NOT EXISTS by_created ON jobs (created);
    CREATE INDEX IF NOT EXISTS by_project ON jobs (project,created);
    CREATE INDEX IF NOT EXISTS by_finished ON jobs (finished);
    CREATE UNIQUE INDEX IF NOT EXISTS claim_key ON jobs (worker,claimKey) WHERE claimKey IS NOT NULL;
    BEGIN IMMEDIATE;
    CREATE TABLE IF NOT EXISTS finished_jobs (project TEXT PRIMARY KEY, count INTEGER NOT NULL);
    CREATE TRIGGER IF NOT EXISTS job_added AFTER INSERT ON jobs BEGIN ${countFinished("new", 1)} END;
    CREATE TRIGGER IF NOT EXISTS job_removed AFTER DELETE ON jobs BEGIN ${countFinished("old", -1)} END;
    CREATE TRIGGER IF NOT EXISTS job_changed AFTER UPDATE OF project, finished ON jobs BEGIN
      ${countFinished("old", -1)} ${countFinished("new", 1)}
    END;
    COMMIT;
  `);
  // A hub before the inventories table kept each inventory inside the machine's info.
  db.exec(`
    BEGIN IMMEDIATE;
    INSERT INTO inventories (id, inventory, error)
      SELECT id, info -> '$.inventory', info ->> '$.inventoryError' FROM machines
      WHERE info -> '$.inventory' IS NOT NULL OR info -> '$.inventoryError' IS NOT NULL
      ON CONFLICT(id) DO UPDATE SET inventory=coalesce(excluded.inventory, inventory),
        digest=CASE WHEN excluded.inventory IS NULL THEN digest END, error=excluded.error;
    UPDATE machines SET info=json_remove(info, '$.inventory', '$.inventoryError')
      WHERE info -> '$.inventory' IS NOT NULL OR info -> '$.inventoryError' IS NOT NULL;
    COMMIT;
  `);
  // The poll reads each machine's agent names from this column instead of parsing its inventory. Each start derives
  // them again, because an older hub, also one a downgrade brings back, writes inventories without them.
  db.exec("BEGIN IMMEDIATE");
  if (!db.prepare("SELECT 1 FROM pragma_table_info('inventories') WHERE name='agents'").get()) {
    db.exec("ALTER TABLE inventories ADD COLUMN agents TEXT");
  }
  db.exec(`
    UPDATE inventories SET agents=(SELECT json_group_array(value ->> 'agent') FROM json_each(inventory)
      WHERE type='object' AND value ->> 'agent' IS NOT NULL)
      WHERE inventory IS NOT NULL;
    COMMIT;
  `);
  // A hub before approvals let a worker take a job for any project it offered. Its offers start unapproved,
  // so a stolen worker token that offered another project does not keep that project's jobs after the upgrade.
  db.exec("CREATE TABLE IF NOT EXISTS approvals (id TEXT, project TEXT, PRIMARY KEY (id,project))");
  // A hub before job_log rewrote a job's whole output in jobs.log for every part. Offsets are only compared with
  // each other, so a moved log may count code points where new parts count UTF-16 units.
  db.exec(`
    CREATE TABLE IF NOT EXISTS job_log (
      job TEXT NOT NULL, seq INTEGER NOT NULL, start INTEGER NOT NULL, stop INTEGER NOT NULL, text TEXT NOT NULL,
      PRIMARY KEY (job, seq)
    ) WITHOUT ROWID;
    CREATE TRIGGER IF NOT EXISTS job_log_removed AFTER DELETE ON jobs BEGIN DELETE FROM job_log WHERE job=old.id; END;
    BEGIN IMMEDIATE;
    INSERT OR IGNORE INTO job_log (job, seq, start, stop, text)
      SELECT id, max(logSeq, 1), 0, length(log), log FROM jobs WHERE log <> '';
    UPDATE jobs SET log='' WHERE log <> '';
    COMMIT;
  `);
  // Every key is SQL text built from constants, so the cache holds a fixed set of statements.
  const prepared = new Map<string, StatementSync>();
  const sql: Statements = (text) => {
    let statement = prepared.get(text);
    if (!statement) {
      statement = db.prepare(text);
      prepared.set(text, statement);
    }
    return statement;
  };
  return { db, sql };
}
