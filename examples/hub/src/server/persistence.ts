import { DatabaseSync } from "node:sqlite";

export type Clock = () => number;
export const jobFields =
  "id, project, task, [commit], pin, worker, state, created, started, finished, exitCode, error, bytes";
export const busy = "('running','publishing','cancelling')";
export const newestFirst = "ORDER BY created DESC, rowid DESC";

const added = [
  ["jobs", "logSeq", "INTEGER NOT NULL DEFAULT 0"],
  ["jobs", "claimKey", "TEXT"],
  ["machines", "badge", "TEXT"],
] as const;

export function openDatabase(file: string) {
  const db = new DatabaseSync(file);
  db.exec(`
    PRAGMA journal_mode = WAL;
    PRAGMA busy_timeout = 3000;
    CREATE TABLE IF NOT EXISTS clients (
      id TEXT, kind TEXT, hash TEXT UNIQUE, PRIMARY KEY (id,kind)
    );
    CREATE TABLE IF NOT EXISTS machines (
      id TEXT PRIMARY KEY, reserved INTEGER DEFAULT 0, seen INTEGER, info TEXT, observed INTEGER, interval INTEGER DEFAULT 3600
    );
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
      exitCode INTEGER, error TEXT, patch BLOB, bytes INTEGER, log TEXT DEFAULT '', lease INTEGER
    );
    CREATE INDEX IF NOT EXISTS by_state ON jobs (state,created);
    CREATE TABLE IF NOT EXISTS changes (repo TEXT, number INTEGER, body TEXT, PRIMARY KEY(repo,number));
  `);
  // A database written by an earlier hub lacks these columns.
  const column = db.prepare("SELECT 1 FROM pragma_table_info(?) WHERE name=?");
  for (const [table, name, definition] of added) {
    if (!column.get(table, name)) db.exec(`ALTER TABLE ${table} ADD COLUMN ${name} ${definition}`);
  }
  db.exec(`
    CREATE INDEX IF NOT EXISTS by_created ON jobs (created);
    CREATE INDEX IF NOT EXISTS by_project ON jobs (project,created);
    CREATE INDEX IF NOT EXISTS by_finished ON jobs (finished);
    CREATE INDEX IF NOT EXISTS finished_by_project ON jobs (project) WHERE finished IS NOT NULL;
    CREATE UNIQUE INDEX IF NOT EXISTS claim_key ON jobs (worker,claimKey) WHERE claimKey IS NOT NULL;
  `);
  return db;
}
