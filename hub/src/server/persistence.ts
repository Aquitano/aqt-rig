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
    PRAGMA busy_timeout = 3000;
    CREATE TABLE IF NOT EXISTS clients (
      id TEXT, kind TEXT, hash TEXT UNIQUE, PRIMARY KEY (id,kind)
    );
    CREATE TABLE IF NOT EXISTS machines (
      id TEXT PRIMARY KEY, reserved INTEGER DEFAULT 0, seen INTEGER, info TEXT, observed INTEGER, interval INTEGER DEFAULT 3600,
      badge TEXT, rejection TEXT
    );
    CREATE TABLE IF NOT EXISTS inventories (id TEXT PRIMARY KEY, inventory TEXT, digest TEXT, error TEXT);
    CREATE TABLE IF NOT EXISTS reports (
      seq INTEGER PRIMARY KEY, id TEXT, event TEXT, body TEXT
    );
    CREATE INDEX IF NOT EXISTS history ON reports (id,seq);
    CREATE TABLE IF NOT EXISTS readings (
      id TEXT, at INTEGER, read REAL, write REAL, busy REAL, PRIMARY KEY (id,at)
    );
    CREATE TABLE IF NOT EXISTS jobs (
      id TEXT PRIMARY KEY, project TEXT, task TEXT, [commit] TEXT, pin TEXT,
      worker TEXT, state TEXT DEFAULT 'queued', created INTEGER, started INTEGER, finished INTEGER,
      exitCode INTEGER, error TEXT, patch BLOB, bytes INTEGER, log TEXT DEFAULT '', lease INTEGER,
      logSeq INTEGER NOT NULL DEFAULT 0, claimKey TEXT
    );
    CREATE INDEX IF NOT EXISTS by_state ON jobs (state,created);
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
  // A hub before approvals let a worker take a job for any project it offered. When the table first appears,
  // each worker keeps the projects of its last heartbeat, so a running fleet keeps its work.
  db.exec("BEGIN IMMEDIATE");
  const upgrading = !db.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='approvals'").get();
  db.exec("CREATE TABLE IF NOT EXISTS approvals (id TEXT, project TEXT, PRIMARY KEY (id,project))");
  if (upgrading) {
    db.exec(`
      INSERT OR IGNORE INTO approvals SELECT m.id, offer.value ->> 'project' FROM machines m, json_each(m.info, '$.offers') offer
      WHERE m.id IN (SELECT id FROM clients WHERE kind='worker')
    `);
  }
  db.exec("COMMIT");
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
