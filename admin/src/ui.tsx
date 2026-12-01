import { createContext, useCallback, useContext, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { Icon } from "./icons";

export interface ToastInput {
  kind: "success" | "error" | "info";
  text: string;
  action?: { label: string; href: string };
}

interface ToastEntry extends ToastInput {
  id: number;
}

const ToastCtx = createContext<(t: ToastInput) => void>(() => {});

export function useToast() {
  return useContext(ToastCtx);
}

export function ToastProvider({ children }: { children: ReactNode }) {
  const [list, setList] = useState<ToastEntry[]>([]);
  const seq = useRef(1);

  const dismiss = useCallback((id: number) => {
    setList((cur) => cur.filter((x) => x.id !== id));
  }, []);

  const push = useCallback((t: ToastInput) => {
    const id = seq.current++;
    setList((cur) => [...cur.slice(-1), { ...t, id }]);
  }, []);

  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div className="toasts" aria-label="Уведомления">
        {list.map((t) => (
          <ToastItem key={t.id} entry={t} onDismiss={() => dismiss(t.id)} />
        ))}
      </div>
    </ToastCtx.Provider>
  );
}

const TOAST_MS = 10_000;

function ToastItem({ entry, onDismiss }: { entry: ToastEntry; onDismiss: () => void }) {
  const auto = entry.kind !== "error";
  const remaining = useRef(TOAST_MS);
  const started = useRef(0);
  const timer = useRef<number | null>(null);
  const [paused, setPaused] = useState(false);

  useEffect(() => {
    if (!auto) return;
    if (paused) {
      if (timer.current !== null) {
        clearTimeout(timer.current);
        timer.current = null;
        remaining.current = Math.max(0, remaining.current - (Date.now() - started.current));
      }
      return;
    }
    started.current = Date.now();
    timer.current = window.setTimeout(onDismiss, remaining.current);
    return () => {
      if (timer.current !== null) {
        clearTimeout(timer.current);
        timer.current = null;
      }
    };
  }, [auto, paused, onDismiss]);

  const icon = entry.kind === "success" ? "check" : entry.kind === "error" ? "alert" : "info";
  return (
    <div
      className={"toast toast-" + entry.kind}
      role={entry.kind === "error" ? "alert" : "status"}
      onMouseEnter={() => setPaused(true)}
      onMouseLeave={() => setPaused(false)}
      onFocus={() => setPaused(true)}
      onBlur={() => setPaused(false)}
    >
      <Icon name={icon} small />
      <div className="toast-body">
        <span>{entry.text}</span>
        {entry.action && (
          <a className="toast-act" href={entry.action.href} target="_blank" rel="noreferrer">
            {entry.action.label}
            <Icon name="ext" small />
          </a>
        )}
      </div>
      <button type="button" className="ghost sm ico" aria-label="Закрыть уведомление" onClick={onDismiss}>
        <Icon name="x" small />
      </button>
    </div>
  );
}

export interface ConfirmOptions {
  title: string;
  body: string;
  cancelLabel: string;
  confirmLabel: string;
  danger?: boolean;
}

const ConfirmCtx = createContext<(opts: ConfirmOptions) => Promise<boolean>>(() => Promise.resolve(false));

export function useConfirm() {
  return useContext(ConfirmCtx);
}

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [req, setReq] = useState<{ opts: ConfirmOptions; resolve: (v: boolean) => void } | null>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const confirmRef = useRef<HTMLButtonElement>(null);
  const prevFocus = useRef<HTMLElement | null>(null);
  const titleId = useId();
  const bodyId = useId();

  const confirm = useCallback((opts: ConfirmOptions) => {
    prevFocus.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    return new Promise<boolean>((resolve) => {
      setReq({ opts, resolve });
    });
  }, []);

  const answer = useCallback(
    (v: boolean) => {
      setReq((cur) => {
        if (cur) cur.resolve(v);
        return null;
      });
      const back = prevFocus.current;
      prevFocus.current = null;
      if (back) setTimeout(() => back.focus(), 0);
    },
    [],
  );

  useEffect(() => {
    if (!req) return;
    cancelRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        answer(false);
      } else if (e.key === "Tab") {
        e.preventDefault();
        if (document.activeElement === cancelRef.current) {
          confirmRef.current?.focus();
        } else {
          cancelRef.current?.focus();
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [req, answer]);

  return (
    <ConfirmCtx.Provider value={confirm}>
      {children}
      {req && (
        <div
          className="dialog-scrim"
          onClick={(e) => {
            if (e.target === e.currentTarget) answer(false);
          }}
        >
          <div className="dialog" role="alertdialog" aria-modal="true" aria-labelledby={titleId} aria-describedby={bodyId}>
            <h2 id={titleId}>{req.opts.title}</h2>
            <p id={bodyId} className="muted">
              {req.opts.body}
            </p>
            <div className="dialog-actions">
              <button ref={cancelRef} type="button" onClick={() => answer(false)}>
                {req.opts.cancelLabel}
              </button>
              <button ref={confirmRef} type="button" className={req.opts.danger ? "danger" : "primary"} onClick={() => answer(true)}>
                {req.opts.confirmLabel}
              </button>
            </div>
          </div>
        </div>
      )}
    </ConfirmCtx.Provider>
  );
}
