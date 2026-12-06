import {useEffect, useState, useCallback} from 'react';
import {useColorMode} from '@docusaurus/theme-common';

export type DaylightPhase = 'dawn' | 'day' | 'dusk' | 'night';
export type DaylightChoice = 'auto' | DaylightPhase;

export const STORAGE_KEY = 'qalum.docs.daylight';
export const DAYLIGHT_EVENT = 'qalum-daylight-change';

export interface PhaseSpec {
  id: DaylightPhase;
  scheme: 'light' | 'dark';
  ground: string;
  surface: string;
  nav: string;
  text: string;
  accent: string;
  brass: string;
  ok: string;
  danger: string;
  timeRange: string;
}

export const PHASE_SPECS: Record<DaylightPhase, PhaseSpec> = {
  dawn: {
    id: 'dawn',
    scheme: 'light',
    ground: '#eef3f8',
    surface: '#ffffff',
    nav: '#e3edf6',
    text: '#1e364a',
    accent: '#245d82',
    brass: '#7a5b38',
    ok: '#226e4e',
    danger: '#ac3432',
    timeRange: '05:00 – 08:00',
  },
  day: {
    id: 'day',
    scheme: 'light',
    ground: '#e9f4fc',
    surface: '#ffffff',
    nav: '#dfeffa',
    text: '#173448',
    accent: '#166284',
    brass: '#755734',
    ok: '#1f6d4d',
    danger: '#ac3432',
    timeRange: '08:00 – 17:00',
  },
  dusk: {
    id: 'dusk',
    scheme: 'dark',
    ground: '#232033',
    surface: '#2e2a42',
    nav: '#1c192a',
    text: '#f0eaf6',
    accent: '#f2be96',
    brass: '#e8bf90',
    ok: '#8ed9b3',
    danger: '#ff9f94',
    timeRange: '17:00 – 21:00',
  },
  night: {
    id: 'night',
    scheme: 'dark',
    ground: '#13233b',
    surface: '#1a2e4c',
    nav: '#101d32',
    text: '#e6eff8',
    accent: '#8eb7d6',
    brass: '#dfc193',
    ok: '#8ed7b0',
    danger: '#ff9e92',
    timeRange: '21:00 – 05:00',
  },
};

export const PHASE_ORDER: DaylightPhase[] = ['dawn', 'day', 'dusk', 'night'];

declare global {
  interface Window {
    __qalumResolveAutoPhase?: (now: Date) => DaylightPhase;
  }
}

export function resolveAutoPhase(now: Date = new Date()): DaylightPhase {
  if (typeof window !== 'undefined' && typeof window.__qalumResolveAutoPhase === 'function') {
    return window.__qalumResolveAutoPhase(now);
  }
  const hour = now.getHours() + now.getMinutes() / 60;
  if (hour < 5 || hour >= 21) return 'night';
  if (hour < 8) return 'dawn';
  if (hour < 17) return 'day';
  return 'dusk';
}

export function resolvePhase(choice: DaylightChoice): DaylightPhase {
  return choice === 'auto' ? resolveAutoPhase() : choice;
}

export function readStoredChoice(): DaylightChoice {
  if (typeof window === 'undefined') return 'auto';
  try {
    const saved = window.localStorage.getItem(STORAGE_KEY);
    if (saved === 'auto' || saved === 'dawn' || saved === 'day' || saved === 'dusk' || saved === 'night') {
      return saved;
    }
  } catch {
    // Ignore storage failures.
  }
  return 'auto';
}

export function applyDaylightDom(choice: DaylightChoice): DaylightPhase {
  const phase = resolvePhase(choice);
  if (typeof document !== 'undefined') {
    const spec = PHASE_SPECS[phase];
    const root = document.documentElement;
    root.dataset.daylight = phase;
    root.dataset.daylightChoice = choice;
    root.style.backgroundColor = spec.ground;
    root.style.colorScheme = spec.scheme;
  }
  if (typeof window !== 'undefined') {
    try {
      window.localStorage.setItem(STORAGE_KEY, choice);
    } catch {
      // Ignore storage failures.
    }
    window.dispatchEvent(
      new CustomEvent(DAYLIGHT_EVENT, {detail: {choice, phase}}),
    );
  }
  return phase;
}

export function useDaylight() {
  const {setColorMode} = useColorMode();
  const [choice, setChoice] = useState<DaylightChoice>('auto');
  const [phase, setPhase] = useState<DaylightPhase>('day');

  useEffect(() => {
    const initialChoice = readStoredChoice();
    const initialPhase = resolvePhase(initialChoice);
    setChoice(initialChoice);
    setPhase(initialPhase);
    setColorMode(PHASE_SPECS[initialPhase].scheme);

    const onDaylightChange = (ev: Event) => {
      const detail = (ev as CustomEvent<{choice: DaylightChoice; phase: DaylightPhase}>).detail;
      if (detail) {
        setChoice(detail.choice);
        setPhase(detail.phase);
      }
    };

    window.addEventListener(DAYLIGHT_EVENT, onDaylightChange);

    // Re-evaluate automatic solar phase periodically when auto is active.
    const timer = window.setInterval(() => {
      const currentChoice = readStoredChoice();
      if (currentChoice === 'auto') {
        const nextPhase = applyDaylightDom('auto');
        setColorMode(PHASE_SPECS[nextPhase].scheme);
      }
    }, 5 * 60 * 1000);

    return () => {
      window.removeEventListener(DAYLIGHT_EVENT, onDaylightChange);
      window.clearInterval(timer);
    };
  }, [setColorMode]);

  const selectChoice = useCallback(
    (next: DaylightChoice) => {
      const resolved = applyDaylightDom(next);
      setChoice(next);
      setPhase(resolved);
      setColorMode(PHASE_SPECS[resolved].scheme);
    },
    [setColorMode],
  );

  return {choice, phase, selectChoice};
}
