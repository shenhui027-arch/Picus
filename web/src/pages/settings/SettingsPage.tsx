import { Suspense } from 'react';
import { Navigate, NavLink, Route, Routes } from 'react-router';
import { settingsSections } from '../../app/settings';

/** The settings page: a section list on the left, the chosen section on the right. */
export function SettingsPage() {
  return (
    <div className="flex h-full flex-col">
      <header className="border-b border-panel-2 px-7 pb-3 pt-4">
        <h1 className="text-xl font-semibold leading-7">设置</h1>
      </header>
      <div className="flex min-h-0 flex-1">
        <nav aria-label="设置分类" className="flex w-[200px] shrink-0 flex-col gap-0.5 overflow-y-auto border-r border-panel-2 py-3.5 pl-5 pr-3">
          {settingsSections.map(section => (
            <NavLink
              key={section.path}
              to={section.path}
              className={({ isActive }) => `flex min-h-[34px] items-center rounded-lg px-2.5 text-sm ${isActive ? 'bg-[#1f1f29] font-medium text-white' : 'text-muted hover:bg-panel hover:text-fg'}`}
            >
              {section.label}
            </NavLink>
          ))}
        </nav>
        <div className="min-w-0 flex-1 overflow-y-auto px-7 py-5">
          <Suspense fallback={<p role="status" className="text-[13px] text-muted">正在载入</p>}>
            <Routes>
              {settingsSections.map(section => <Route key={section.path} path={`${section.path}/*`} element={<section.component />} />)}
              <Route path="*" element={<Navigate to={settingsSections[0].path} replace />} />
            </Routes>
          </Suspense>
        </div>
      </div>
    </div>
  );
}
