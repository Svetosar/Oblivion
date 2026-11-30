import { useEffect, useRef, useState } from "react";

export interface TrailPoint {
  t: number;
  x: number;
  y: number;
}

export interface PuzzleResult {
  id: string;
  x: number;
  trail: TrailPoint[];
}

const TRACK_W = 280;
const PIECE_W = 44;
const MAX_X = TRACK_W - PIECE_W;

export function Puzzle({
  puzzleId,
  puzzleY,
  onSolve,
  onRefresh,
}: {
  puzzleId: string;
  puzzleY: number;
  onSolve: (res: PuzzleResult) => void;
  onRefresh: () => void;
}) {
  const [x, setX] = useState(0);
  const [dragging, setDragging] = useState(false);
  const [solved, setSolved] = useState(false);
  const startRef = useRef<{ clientX: number; t0: number; trail: TrailPoint[] } | null>(null);
  const kbRef = useRef<{ t0: number; trail: TrailPoint[] } | null>(null);

  useEffect(() => {
    setX(0);
    setDragging(false);
    setSolved(false);
    startRef.current = null;
    kbRef.current = null;
  }, [puzzleId]);

  const clamp = (v: number) => Math.max(0, Math.min(MAX_X, Math.round(v)));

  const onDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (solved) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    setDragging(true);
    startRef.current = {
      clientX: e.clientX - x,
      t0: performance.now(),
      trail: [{ t: 0, x, y: Math.round(e.clientY) }],
    };
  };

  const onMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!dragging || !startRef.current) return;
    const nx = clamp(e.clientX - startRef.current.clientX);
    setX(nx);
    const t = Math.round(performance.now() - startRef.current.t0);
    const trail = startRef.current.trail;
    const last = trail[trail.length - 1];
    if (!last || (t - last.t >= 12 && (nx !== last.x || Math.round(e.clientY) !== last.y))) {
      if (trail.length < 150) {
        trail.push({ t, x: nx, y: Math.round(e.clientY) });
      }
    }
  };

  const onUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!dragging || !startRef.current) return;
    setDragging(false);
    const nx = clamp(e.clientX - startRef.current.clientX);
    setX(nx);
    const t = Math.round(performance.now() - startRef.current.t0);
    const trail = startRef.current.trail;
    trail.push({ t, x: nx, y: Math.round(e.clientY) });
    if (nx > 10) {
      setSolved(true);
      onSolve({ id: puzzleId, x: nx, trail });
    } else {
      setX(0);
    }
    startRef.current = null;
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (solved) return;
    if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
      e.preventDefault();
      const step = e.shiftKey ? 12 : 6;
      const nx = clamp(x + (e.key === "ArrowRight" ? step : -step));
      if (!kbRef.current) {
        kbRef.current = { t0: performance.now(), trail: [{ t: 0, x, y: 0 }] };
      }
      const t = Math.round(performance.now() - kbRef.current.t0);
      if (kbRef.current.trail.length < 150) {
        kbRef.current.trail.push({ t, x: nx, y: 0 });
      }
      setX(nx);
    } else if ((e.key === "Enter" || e.key === " ") && x > 10 && kbRef.current) {
      e.preventDefault();
      const t = Math.round(performance.now() - kbRef.current.t0);
      const trail = kbRef.current.trail;
      trail.push({ t, x, y: 0 });
      setSolved(true);
      onSolve({ id: puzzleId, x, trail });
      kbRef.current = null;
    }
  };

  return (
    <div style={{ marginTop: 16 }}>
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 6 }}>
        <span style={{ fontSize: "var(--text-sm)", fontWeight: 500 }}>
          {solved ? "Позиция выбрана — нажмите «Войти»" : "Совместите кусочек пазла с вырезом"}
        </span>
        <button type="button" className="ghost sm" onClick={onRefresh}>
          Обновить
        </button>
      </div>
      <div
        style={{
          position: "relative",
          width: TRACK_W,
          height: 140,
          borderRadius: 8,
          overflow: "hidden",
          userSelect: "none",
          touchAction: "none",
          border: "1px solid var(--border)",
        }}
      >
        <img
          src={`/api/v1/auth/captcha/${puzzleId}/bg.png`}
          alt="Фон проверки"
          width={280}
          height={140}
          draggable={false}
          style={{ display: "block", pointerEvents: "none" }}
        />
        <img
          src={`/api/v1/auth/captcha/${puzzleId}/piece.png`}
          alt=""
          width={44}
          height={44}
          draggable={false}
          style={{
            position: "absolute",
            top: puzzleY,
            left: x,
            pointerEvents: "none",
            filter: "drop-shadow(0 2px 4px rgba(0,0,0,0.45))",
          }}
        />
      </div>
      <div
        onPointerDown={onDown}
        onPointerMove={onMove}
        onPointerUp={onUp}
        onPointerCancel={onUp}
        onKeyDown={onKeyDown}
        role="slider"
        aria-label="Перетащите ползунок, чтобы совместить пазл"
        aria-valuemin={0}
        aria-valuemax={MAX_X}
        aria-valuenow={x}
        tabIndex={0}
        style={{
          position: "relative",
          width: TRACK_W,
          height: 40,
          marginTop: 8,
          borderRadius: 8,
          border: "1px solid var(--border)",
          background: "var(--bg-muted, #f4f4f2)",
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          fontSize: "var(--text-sm)",
          color: "var(--muted)",
          cursor: dragging ? "grabbing" : "grab",
          userSelect: "none",
          touchAction: "none",
        }}
      >
        <span>{dragging || solved ? "" : "Потяните ползунок вправо →"}</span>
        <div
          style={{
            position: "absolute",
            left: x,
            top: 2,
            width: PIECE_W - 2,
            height: 34,
            borderRadius: 6,
            background: solved ? "var(--accent, #141413)" : "var(--fg, #141413)",
            color: "#fff",
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            fontWeight: 600,
            pointerEvents: "none",
          }}
        >
          ⇆
        </div>
      </div>
    </div>
  );
}
