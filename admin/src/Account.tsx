import { useState, type FormEvent } from "react";
import { ROLE_RU, api, errMsg, type Me } from "./api";
import { useToast } from "./ui";

export function Account({ me, onMeUpdate }: { me: Me; onMeUpdate?: (next: Me) => void }) {
  const [byline, setByline] = useState(me.default_byline ?? "");
  const [bylineErr, setBylineErr] = useState("");
  const [cur, setCur] = useState("");
  const [next, setNext] = useState("");
  const [pwErr, setPwErr] = useState("");
  const toast = useToast();

  const saveProfile = async (e: FormEvent) => {
    e.preventDefault();
    setBylineErr("");
    try {
      const r = await api<{ default_byline: string }>("PUT", "/auth/profile", { default_byline: byline });
      setByline(r.default_byline);
      onMeUpdate?.({ ...me, default_byline: r.default_byline });
      toast({ kind: "success", text: "Сохранено" });
    } catch (e) {
      setBylineErr(errMsg(e));
    }
  };

  const submitPassword = async (e: FormEvent) => {
    e.preventDefault();
    setPwErr("");
    try {
      await api("POST", "/auth/password", { current: cur, new: next });
      setCur("");
      setNext("");
      toast({ kind: "success", text: "Пароль изменён. Другие ваши сессии завершены." });
    } catch (e) {
      setPwErr(errMsg(e));
    }
  };

  return (
    <>
      <div className="top">
        <h1>Аккаунт</h1>
      </div>
      <p className="muted" style={{ margin: 0 }}>
        {me.username}, {ROLE_RU[me.role] ?? me.role}
      </p>
      <form className="card" onSubmit={(e) => void saveProfile(e)} style={{ maxWidth: "34rem" }}>
        <h2>Профиль автора</h2>
        <label style={{ marginTop: 0 }}>
          Имя автора по умолчанию
          <input
            value={byline}
            onChange={(e) => setByline(e.target.value)}
            pattern="[A-Za-z0-9][A-Za-z0-9 ._\-]{1,31}"
            maxLength={32}
            placeholder="Marina K."
            autoComplete="off"
          />
          <span className="help">Латиница, цифры, пробел, точка, 2–32 символа. Не может совпадать с логином. Подставляется в новые материалы</span>
        </label>
        {bylineErr && (
          <div className="err-box" role="alert" style={{ marginTop: 16 }}>
            {bylineErr}
          </div>
        )}
        <div style={{ marginTop: 20 }}>
          <button className="primary">Сохранить профиль</button>
        </div>
      </form>
      <form className="card" onSubmit={(e) => void submitPassword(e)} style={{ maxWidth: "34rem" }}>
        <h2>Смена пароля</h2>
        <label style={{ marginTop: 0 }}>
          Текущий пароль
          <input type="password" value={cur} onChange={(e) => setCur(e.target.value)} autoComplete="current-password" required />
        </label>
        <label>
          Новый пароль
          <input type="password" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" required minLength={15} />
          <span className="help">Не меньше 15 символов: латинские буквы, цифры и знаки</span>
        </label>
        {pwErr && (
          <div className="err-box" role="alert" style={{ marginTop: 16 }}>
            {pwErr}
          </div>
        )}
        <div style={{ marginTop: 20 }}>
          <button className="primary">Сменить пароль</button>
        </div>
      </form>
    </>
  );
}
