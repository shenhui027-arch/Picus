import { useState, type FormEvent } from 'react';
import { useLogin } from '../lib/session';

export function LoginPage() {
  const login = useLogin();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');

  function submit(event: FormEvent) {
    event.preventDefault();
    login.mutate({ username: username.trim(), password });
  }

  return (
    <div className="grid h-full place-items-center px-4">
      <form onSubmit={submit} className="flex w-full max-w-[360px] flex-col gap-4 rounded-xl border border-line bg-panel p-6">
        <div className="flex items-center gap-2.5">
          <svg aria-hidden width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="var(--color-accent-fg)" strokeWidth="1.8" strokeLinecap="round">
            <circle cx="6" cy="6" r="2.5" /><circle cx="18" cy="9" r="2.5" /><circle cx="9" cy="18" r="2.5" />
            <path d="M8.3 7 15.6 8.4M7 8.3 8.4 15.6M16.4 11 10.8 16.4" />
          </svg>
          <div>
            <h1 className="text-lg font-semibold leading-6">啄木鸟 Picus</h1>
            <p className="text-[13px] text-muted">基于运维的智能管理平台</p>
          </div>
        </div>
        <label className="flex flex-col gap-1 text-[13px] text-muted">
          用户名
          <input
            value={username} onChange={event => setUsername(event.target.value)} autoComplete="username" autoFocus required
            className="h-9 rounded-lg border border-line-strong bg-bg px-3 text-sm text-fg"
          />
        </label>
        <label className="flex flex-col gap-1 text-[13px] text-muted">
          密码
          <input
            type="password" value={password} onChange={event => setPassword(event.target.value)} autoComplete="current-password" required
            className="h-9 rounded-lg border border-line-strong bg-bg px-3 text-sm text-fg"
          />
        </label>
        {login.error && <p role="alert" className="rounded-lg border border-[#7f1d1d] bg-bad-soft px-3 py-2 text-[13px] text-[#fca5a5]">{login.error.message}</p>}
        <button type="submit" disabled={login.isPending} className="h-9 rounded-lg bg-accent text-[13px] font-semibold text-white disabled:opacity-60">
          {login.isPending ? '正在登录' : '登录'}
        </button>
      </form>
    </div>
  );
}
