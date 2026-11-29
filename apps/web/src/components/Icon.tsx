import type { ReactNode } from 'react';
import type { RouteName } from '../router/paths';

const PATHS: Record<RouteName, ReactNode> = {
  today: (
    <>
      <rect x="3" y="5" width="18" height="16" rx="2" />
      <path d="M8 3v4M16 3v4M3 10h18" />
    </>
  ),
  tasks: (
    <>
      <path d="m3 6 2 2 4-4" />
      <path d="M13 6h8" />
      <path d="m3 14 2 2 4-4" />
      <path d="M13 14h8" />
    </>
  ),
  capture: (
    <>
      <circle cx="12" cy="12" r="9" />
      <path d="M12 8v8M8 12h8" />
    </>
  ),
  finance: (
    <>
      <rect x="2" y="6" width="20" height="13" rx="2" />
      <path d="M2 10h20" />
      <circle cx="17" cy="14.5" r="1" />
    </>
  ),
  health: (
    <path d="M20.8 5.6a5.4 5.4 0 0 0-7.7 0L12 6.7l-1.1-1.1a5.4 5.4 0 0 0-7.7 7.7l1.1 1.1L12 22l7.7-7.6 1.1-1.1a5.4 5.4 0 0 0 0-7.7z" />
  ),
  backup: (
    <>
      <path d="M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z" />
      <path d="M14 3v6h6" />
      <path d="M12 11v6M9 14h6" />
    </>
  ),
  mcp: (
    <>
      <circle cx="7" cy="12" r="3" />
      <circle cx="17" cy="6" r="2.5" />
      <circle cx="17" cy="18" r="2.5" />
      <path d="M9.7 10.7 14.8 7M9.7 13.3l5.1 3.7" />
    </>
  ),
  settings: (
    <>
      <path d="M4 6h16M4 12h16M4 18h16" />
      <circle cx="9" cy="6" r="2" fill="var(--color-surface, #fff)" />
      <circle cx="15" cy="12" r="2" fill="var(--color-surface, #fff)" />
      <circle cx="7" cy="18" r="2" fill="var(--color-surface, #fff)" />
    </>
  ),
};

export function NavIcon({ name }: { name: RouteName }) {
  return (
    <svg
      className="nav-icon"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.7"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {PATHS[name]}
    </svg>
  );
}
