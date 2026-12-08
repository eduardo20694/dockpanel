import type { SVGProps } from 'react'

export type IconProps = SVGProps<SVGSVGElement> & { size?: number }

function base({ size = 18, strokeWidth = 1.75, ...rest }: IconProps) {
  return {
    width: size,
    height: size,
    viewBox: '0 0 24 24',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
    'aria-hidden': true,
    ...rest,
  }
}

export type Icon = (p: IconProps) => JSX.Element

export const IconGrid: Icon = (p) => (
  <svg {...base(p)}><rect x="3" y="3" width="7.5" height="7.5" rx="2" /><rect x="13.5" y="3" width="7.5" height="7.5" rx="2" /><rect x="3" y="13.5" width="7.5" height="7.5" rx="2" /><rect x="13.5" y="13.5" width="7.5" height="7.5" rx="2" /></svg>
)
export const IconZap: Icon = (p) => (
  <svg {...base(p)}><path d="M13 2L4 14h7l-1 8 9-12h-7l1-8z" /></svg>
)
export const IconAlert: Icon = (p) => (
  <svg {...base(p)}><path d="M10.3 3.9L1.8 18a2 2 0 001.7 3h17a2 2 0 001.7-3L13.7 3.9a2 2 0 00-3.4 0z" /><path d="M12 9v4M12 17h.01" /></svg>
)
export const IconActivity: Icon = (p) => (
  <svg {...base(p)}><path d="M22 12h-4l-3 9L9 3l-3 9H2" /></svg>
)
export const IconLogs: Icon = (p) => (
  <svg {...base(p)}><path d="M4 6h16M4 12h10M4 18h13" /></svg>
)
export const IconBell: Icon = (p) => (
  <svg {...base(p)}><path d="M18 8A6 6 0 006 8c0 7-3 9-3 9h18s-3-2-3-9" /><path d="M13.7 21a2 2 0 01-3.4 0" /></svg>
)
export const IconGitBranch: Icon = (p) => (
  <svg {...base(p)}><circle cx="6" cy="5" r="2.2" /><circle cx="6" cy="19" r="2.2" /><circle cx="18" cy="7" r="2.2" /><path d="M6 7.2v9.6M18 9.2c0 5-6 4-11.2 7.6" /></svg>
)
export const IconRepo: Icon = (p) => (
  <svg {...base(p)}><path d="M5 4.5A2.5 2.5 0 017.5 2H19v16H7.5A2.5 2.5 0 005 20.5z" /><path d="M5 20.5A2.5 2.5 0 007.5 23H19v-5" /><path d="M9 7h6" /></svg>
)
export const IconRocket: Icon = (p) => (
  <svg {...base(p)}><path d="M4.5 16.5c-1.5 1.3-2 5-2 5s3.7-.5 5-2c.7-.8.7-2.1-.1-2.9a2.2 2.2 0 00-2.9-.1z" /><path d="M12 15l-3-3a22 22 0 012-4A12.9 12.9 0 0122 2c0 2.7-.8 7.5-6 11a22.4 22.4 0 01-4 2z" /><path d="M9 12H4s.6-3 2-4c1.6-1.1 5 0 5 0M12 15v5s3-.6 4-2c1.1-1.6 0-5 0-5" /></svg>
)
export const IconLayers: Icon = (p) => (
  <svg {...base(p)}><path d="M12 2L2 7l10 5 10-5-10-5z" /><path d="M2 17l10 5 10-5M2 12l10 5 10-5" /></svg>
)
export const IconSwarm: Icon = (p) => (
  <svg {...base(p)}><path d="M12 2.5l4 2.3v4.6l-4 2.3-4-2.3V4.8z" /><path d="M7 12.3l4 2.3v4.6l-4 2.3-4-2.3v-4.6z" /><path d="M17 12.3l4 2.3v4.6l-4 2.3-4-2.3v-4.6z" /></svg>
)
export const IconKube: Icon = (p) => (
  <svg {...base(p)}><path d="M12 2.5l8 3.9 2 8.6-5.6 6.9H7.6L2 15l2-8.6z" /><circle cx="12" cy="12" r="2.6" /><path d="M12 6v3.4M12 14.6V18M6.6 9.4l3 1.4M14.4 13.2l3 1.4M17.4 9.4l-3 1.4M9.6 13.2l-3 1.4" /></svg>
)
export const IconHistory: Icon = (p) => (
  <svg {...base(p)}><path d="M3.5 12a8.5 8.5 0 102.5-6" /><path d="M3 4v4h4" /><path d="M12 7.5V12l3 2" /></svg>
)
export const IconCompose: Icon = (p) => (
  <svg {...base(p)}><path d="M14 3H7a2 2 0 00-2 2v14a2 2 0 002 2h10a2 2 0 002-2V8z" /><path d="M14 3v5h5" /><path d="M9 13h6M9 17h4" /></svg>
)
export const IconSync: Icon = (p) => (
  <svg {...base(p)}><path d="M21 12a9 9 0 01-15.5 6.3L3 16" /><path d="M3 12a9 9 0 0115.5-6.3L21 8" /><path d="M21 3v5h-5M3 21v-5h5" /></svg>
)
export const IconTemplate: Icon = (p) => (
  <svg {...base(p)}><rect x="3" y="3" width="18" height="7" rx="2" /><rect x="3" y="14" width="8" height="7" rx="2" /><rect x="15" y="14" width="6" height="7" rx="2" /></svg>
)
export const IconArrowUp: Icon = (p) => (
  <svg {...base(p)}><circle cx="12" cy="12" r="9.5" /><path d="M8 12l4-4 4 4M12 16V8" /></svg>
)
export const IconCode: Icon = (p) => (
  <svg {...base(p)}><path d="M16 18l6-6-6-6M8 6l-6 6 6 6" /></svg>
)
export const IconBox: Icon = (p) => (
  <svg {...base(p)}><path d="M21 16V8a2 2 0 00-1-1.7l-7-4a2 2 0 00-2 0l-7 4A2 2 0 003 8v8a2 2 0 001 1.7l7 4a2 2 0 002 0l7-4a2 2 0 001-1.7z" /><path d="M3.3 7L12 12l8.7-5M12 22V12" /></svg>
)
export const IconImage: Icon = (p) => (
  <svg {...base(p)}><rect x="3" y="3" width="18" height="18" rx="3" /><circle cx="8.5" cy="8.5" r="1.5" /><path d="M21 15l-5-5L5 21" /></svg>
)
export const IconDisk: Icon = (p) => (
  <svg {...base(p)}><ellipse cx="12" cy="5" rx="9" ry="3" /><path d="M21 12c0 1.7-4 3-9 3s-9-1.3-9-3" /><path d="M3 5v14c0 1.7 4 3 9 3s9-1.3 9-3V5" /></svg>
)
export const IconNetwork: Icon = (p) => (
  <svg {...base(p)}><rect x="9" y="2" width="6" height="6" rx="1.5" /><rect x="2" y="16" width="6" height="6" rx="1.5" /><rect x="16" y="16" width="6" height="6" rx="1.5" /><path d="M5 16v-2a2 2 0 012-2h10a2 2 0 012 2v2M12 8v4" /></svg>
)
export const IconFolder: Icon = (p) => (
  <svg {...base(p)}><path d="M3 6.5A2.5 2.5 0 015.5 4h3.6a2 2 0 011.6.8l1.1 1.4h6.7A2.5 2.5 0 0121 8.7v8.8a2.5 2.5 0 01-2.5 2.5h-13A2.5 2.5 0 013 17.5z" /></svg>
)
export const IconTrash: Icon = (p) => (
  <svg {...base(p)}><path d="M3 6h18M8 6V4h8v2M19 6l-1 14a2 2 0 01-2 2H8a2 2 0 01-2-2L5 6M10 11v6M14 11v6" /></svg>
)
export const IconSatellite: Icon = (p) => (
  <svg {...base(p)}><path d="M5 19a7 7 0 010-10M19 5a7 7 0 010 10" /><path d="M8.5 15.5a3 3 0 010-4M15.5 8.5a3 3 0 010 4" /><circle cx="12" cy="12" r="1.3" /></svg>
)
export const IconShield: Icon = (p) => (
  <svg {...base(p)}><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" /><path d="M9 12l2 2 4-4" /></svg>
)
export const IconLock: Icon = (p) => (
  <svg {...base(p)}><rect x="4" y="11" width="16" height="10" rx="2.5" /><path d="M8 11V7a4 4 0 018 0v4" /></svg>
)
export const IconKey: Icon = (p) => (
  <svg {...base(p)}><circle cx="7.5" cy="15.5" r="4.5" /><path d="M10.7 12.3L21 2M17 6l3 3M14 9l2 2" /></svg>
)
export const IconClock: Icon = (p) => (
  <svg {...base(p)}><circle cx="12" cy="12" r="9.5" /><path d="M12 7v5l3 2" /></svg>
)
export const IconFingerprint: Icon = (p) => (
  <svg {...base(p)}><path d="M12 11v3a8 8 0 01-1.5 4.7M8 21a12 12 0 001.2-2M16 10.6V12c0 3.7-.9 6.4-2 8.5M2 12a10 10 0 0118-6M4.5 17.5A10 10 0 004 12M22 12c0 2.3-.3 4.4-.9 6.2M8 12a4 4 0 017.5-2" /></svg>
)
export const IconBuilding: Icon = (p) => (
  <svg {...base(p)}><rect x="4" y="2" width="16" height="20" rx="2" /><path d="M9 22v-4h6v4M8 6h.01M12 6h.01M16 6h.01M8 10h.01M12 10h.01M16 10h.01M8 14h.01M12 14h.01M16 14h.01" /></svg>
)
export const IconMegaphone: Icon = (p) => (
  <svg {...base(p)}><path d="M3 11v2a2 2 0 002 2h1l4 4V5L6 9H5a2 2 0 00-2 2z" /><path d="M14 8a5 5 0 010 8M17.5 5a9 9 0 010 14" /></svg>
)
export const IconTelescope: Icon = (p) => (
  <svg {...base(p)}><circle cx="12" cy="12" r="3" /><path d="M2.5 12S6 5 12 5s9.5 7 9.5 7-3.5 7-9.5 7-9.5-7-9.5-7z" /></svg>
)
export const IconReport: Icon = (p) => (
  <svg {...base(p)}><path d="M14 2H6a2 2 0 00-2 2v16a2 2 0 002 2h12a2 2 0 002-2V8z" /><path d="M14 2v6h6M8 17v-3M12 17v-6M16 17v-4" /></svg>
)
export const IconSearch: Icon = (p) => (
  <svg {...base(p)}><circle cx="11" cy="11" r="7" /><path d="M20.5 20.5L16 16" /></svg>
)
export const IconSun: Icon = (p) => (
  <svg {...base(p)}><circle cx="12" cy="12" r="4" /><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" /></svg>
)
export const IconMoon: Icon = (p) => (
  <svg {...base(p)}><path d="M21 12.8A9 9 0 1111.2 3a7 7 0 009.8 9.8z" /></svg>
)
export const IconMenu: Icon = (p) => (
  <svg {...base(p)}><path d="M4 7h16M4 12h16M4 17h16" /></svg>
)
export const IconClose: Icon = (p) => (
  <svg {...base(p)}><path d="M6 6l12 12M18 6L6 18" /></svg>
)
export const IconLogout: Icon = (p) => (
  <svg {...base(p)}><path d="M9 21H5a2 2 0 01-2-2V5a2 2 0 012-2h4M16 17l5-5-5-5M21 12H9" /></svg>
)
export const IconChevron: Icon = (p) => (
  <svg {...base(p)}><path d="M9 6l6 6-6 6" /></svg>
)
export const IconServer: Icon = (p) => (
  <svg {...base(p)}><rect x="2.5" y="3" width="19" height="7.5" rx="2" /><rect x="2.5" y="13.5" width="19" height="7.5" rx="2" /><path d="M6.5 6.8h.01M6.5 17.3h.01" /></svg>
)
export const IconCheck: Icon = (p) => (
  <svg {...base(p)}><path d="M5 12.5l4.5 4.5L19 7.5" /></svg>
)
export const IconPlay: Icon = (p) => (
  <svg {...base(p)}><path d="M7 4.5v15a1 1 0 001.5.9l12-7.5a1 1 0 000-1.8l-12-7.5A1 1 0 007 4.5z" /></svg>
)
export const IconSparkles: Icon = (p) => (
  <svg {...base(p)}><path d="M12 3l1.8 4.7L18.5 9.5l-4.7 1.8L12 16l-1.8-4.7L5.5 9.5l4.7-1.8z" /><path d="M19 15l.8 2.2L22 18l-2.2.8L19 21l-.8-2.2L16 18l2.2-.8zM5 2l.6 1.4L7 4l-1.4.6L5 6l-.6-1.4L3 4l1.4-.6z" /></svg>
)
export const IconCpu: Icon = (p) => (
  <svg {...base(p)}><rect x="5" y="5" width="14" height="14" rx="2.5" /><rect x="9" y="9" width="6" height="6" rx="1" /><path d="M9 2v3M15 2v3M9 19v3M15 19v3M2 9h3M2 15h3M19 9h3M19 15h3" /></svg>
)
export const IconMemory: Icon = (p) => (
  <svg {...base(p)}><rect x="2" y="6" width="20" height="12" rx="2" /><path d="M6 10v4M10 10v4M14 10v4M18 10v4" /></svg>
)
export const IconArrowRight: Icon = (p) => (
  <svg {...base(p)}><path d="M5 12h14M13 6l6 6-6 6" /></svg>
)
