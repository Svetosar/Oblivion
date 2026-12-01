import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { ApiError, api, errMsg, type Session } from "./api";
import { solvePoW } from "./pow";
import { Puzzle, type PuzzleResult } from "./Puzzle";

function Form({ title, children, onSubmit, submit, error, busy }: {
  title: string;
  children: React.ReactNode;
  onSubmit: () => void;
  submit: string;
  error: string;
  busy: boolean;
}) {
  return (
    <main className="login">
      <a className="brand" href="#/" aria-label="Админка">
        <i className="dot" />
        Админка
      </a>
      <form
        className="card center-card"
        onSubmit={(e: FormEvent) => {
          e.preventDefault();
          onSubmit();
        }}
      >
        <h1>{title}</h1>
        {error && (
          <div className="err-box" role="alert">
            {error}
          </div>
        )}
        {children}
        <button type="submit" className="primary" disabled={busy} style={{ width: "100%", minHeight: 48, marginTop: 20 }}>
          {submit}
        </button>
      </form>
    </main>
  );
}

// After this many failed attempts in a row the sign-in screen offers a gentle way out.
const GENTLE_HINT_AFTER = 3;

interface Challenge {
  salt: string;
  difficulty: number;
  exp: number;
  sig: string;
  puzzle_required: boolean;
  puzzle_id?: string;
  puzzle_y?: number;
}

export function Login({ onDone, note }: { onDone: (s: Session) => void; note?: string }) {
  const [u, setU] = useState("");
  const [p, setP] = useState("");
  const [website, setWebsite] = useState("");
  const [err, setErr] = useState("");
  const [fails, setFails] = useState(0);
  const [busy, setBusy] = useState(false);
  const [statusText, setStatusText] = useState("");
  const [ch, setCh] = useState<Challenge | null>(null);
  const [puzzleRes, setPuzzleRes] = useState<PuzzleResult | null>(null);
  const mountAt = useRef(Date.now());

  const loadChallenge = useCallback(async () => {
    setPuzzleRes(null);
    try {
      const next = await api<Challenge>("GET", "/auth/challenge");
      setCh(next);
      return next;
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) {
        window.location.reload();
      }
      return null;
    }
  }, []);

  useEffect(() => {
    void loadChallenge();
  }, [loadChallenge]);

  const submit = async () => {
    if (ch?.puzzle_required && !puzzleRes) {
      setErr("Перетащите кусочек пазла на место.");
      return;
    }
    setBusy(true);
    setErr("");
    try {
      const cur = ch ?? (await loadChallenge());
      if (!cur) {
        setErr("Не удалось получить проверку безопасности. Обновите страницу.");
        return;
      }
      setStatusText("Проверка браузера…");
      const nonce = await solvePoW(cur.salt, cur.difficulty);
      setStatusText("");
      onDone(
        await api<Session>("POST", "/auth/login", {
          username: u,
          password: p,
          website,
          form_ms: Math.max(1, Date.now() - mountAt.current),
          challenge: {
            salt: cur.salt,
            nonce,
            exp: cur.exp,
            difficulty: cur.difficulty,
            sig: cur.sig,
          },
          puzzle: puzzleRes ?? undefined,
        }),
      );
    } catch (e) {
      setStatusText("");
      if (e instanceof ApiError && e.status === 401) {
        setErr("Имя пользователя или пароль не подошли. Проверьте раскладку клавиатуры и Caps Lock.");
        setFails((n) => n + 1);
        setP("");
      } else if (e instanceof ApiError && e.status === 404) {
        window.location.reload();
        return;
      } else if (e instanceof ApiError && e.status === 403 && e.message === "puzzle_required") {
        setErr("Подтвердите вход: совместите кусочек пазла с вырезом.");
      } else if (e instanceof ApiError && e.status === 403 && e.message === "puzzle_failed") {
        setErr("Пазл не совпал. Попробуйте перетащить его ещё раз.");
      } else {
        setErr(errMsg(e));
      }
      await loadChallenge();
    } finally {
      setStatusText("");
      setBusy(false);
    }
  };
  return (
    <Form title="Вход в редакцию" onSubmit={() => void submit()} submit={statusText || "Войти"} error={err} busy={busy}>
      {note && (
        <div className="warn" role="alert">
          {note}
        </div>
      )}
      <div style={{ position: "absolute", left: "-9999px", opacity: 0, pointerEvents: "none" }} aria-hidden="true">
        <label>
          Website
          <input tabIndex={-1} autoComplete="off" value={website} onChange={(e) => setWebsite(e.target.value)} />
        </label>
      </div>
      <label>
        Имя пользователя
        <input value={u} onChange={(e) => setU(e.target.value)} autoComplete="username" spellCheck={false} autoFocus required style={{ minHeight: 48 }} />
      </label>
      <label>
        Пароль
        <input type="password" value={p} onChange={(e) => setP(e.target.value)} autoComplete="current-password" required style={{ minHeight: 48 }} />
      </label>
      {ch?.puzzle_required && ch.puzzle_id && (
        <Puzzle
          puzzleId={ch.puzzle_id}
          puzzleY={ch.puzzle_y ?? 40}
          onSolve={setPuzzleRes}
          onRefresh={() => void loadChallenge()}
        />
      )}
      {fails >= GENTLE_HINT_AFTER && (
        <p className="muted" style={{ margin: "16px 0 0", fontSize: "var(--text-sm)" }}>
          Не получается войти? Ничего страшного: администратор редакции может задать вам новый пароль.
        </p>
      )}
    </Form>
  );
}

export function Setup({ onDone }: { onDone: (s: Session) => void }) {
  const [token, setToken] = useState("");
  const [u, setU] = useState("");
  const [p, setP] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    setBusy(true);
    setErr("");
    try {
      onDone(await api<Session>("POST", "/auth/setup", { token, username: u, password: p }));
    } catch (e) {
      setErr(errMsg(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Form title="Создайте администратора" onSubmit={() => void submit()} submit="Создать аккаунт" error={err} busy={busy}>
      <p className="muted">
        Пользователей пока нет. Одноразовый код установки записан в журнале сервера при запуске (ищите <code>setup_token</code>).
      </p>
      <label>
        Код установки
        <input value={token} onChange={(e) => setToken(e.target.value.trim())} autoComplete="off" required />
      </label>
      <label>
        Имя пользователя
        <input value={u} onChange={(e) => setU(e.target.value)} autoComplete="username" required minLength={3} maxLength={32} />
      </label>
      <label>
        Пароль
        <input type="password" value={p} onChange={(e) => setP(e.target.value)} autoComplete="new-password" required minLength={15} />
        <span className="help">Не меньше 15 символов: латинские буквы, цифры и знаки</span>
      </label>
    </Form>
  );
}
