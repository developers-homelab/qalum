import React, {useState, useRef, useEffect} from 'react';
import {translate} from '@docusaurus/Translate';
import type {Props} from '@theme/ColorModeToggle';
import {
  useDaylight,
  PHASE_SPECS,
  PHASE_ORDER,
  type DaylightChoice,
  type DaylightPhase,
} from '../daylight';
import styles from './styles.module.css';

function phaseLabel(phase: DaylightPhase): string {
  switch (phase) {
    case 'dawn':
      return translate({id: 'qalum.daylight.dawn', message: '清晨'});
    case 'day':
      return translate({id: 'qalum.daylight.day', message: '白天'});
    case 'dusk':
      return translate({id: 'qalum.daylight.dusk', message: '傍晚'});
    case 'night':
      return translate({id: 'qalum.daylight.night', message: '夜晚'});
  }
}

function phaseSubtitle(phase: DaylightPhase): string {
  switch (phase) {
    case 'dawn':
      return translate({id: 'qalum.daylight.dawnSub', message: '回巢 · 晨霧藍'});
    case 'day':
      return translate({id: 'qalum.daylight.daySub', message: '巢中睡覺 · 晴朗天藍'});
    case 'dusk':
      return translate({id: 'qalum.daylight.duskSub', message: '甦醒 · 暮色紫灰'});
    case 'night':
      return translate({id: 'qalum.daylight.nightSub', message: '起床活動 · 深邃星夜'});
  }
}

export default function ColorModeToggle(_props: Props): React.ReactElement {
  const {choice, phase, selectChoice} = useDaylight();
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (ev: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(ev.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') setOpen(false);
    };
    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [open]);

  const currentSpec = PHASE_SPECS[phase];
  const autoLabel = translate({id: 'qalum.daylight.auto', message: '當地時間'});
  const autoSub = translate({
    id: 'qalum.daylight.autoSub',
    message: '依太陽高度角自動切換',
  });
  const buttonTitle = translate({
    id: 'qalum.daylight.buttonLabel',
    message: '四時光影主題',
  });

  const handleSelect = (next: DaylightChoice) => {
    selectChoice(next);
    setOpen(false);
  };

  return (
    <div className={styles.wrapper} ref={wrapRef}>
      <button
        type="button"
        className={styles.trigger}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={buttonTitle}
        title={buttonTitle}
        onClick={() => setOpen((v) => !v)}>
        <span
          className={styles.swatch}
          style={{
            background: currentSpec.ground,
            borderColor: currentSpec.accent,
          }}>
          <span
            className={styles.swatchDot}
            style={{background: currentSpec.accent}}
          />
        </span>
        <span className={styles.label}>
          {choice === 'auto' ? `${phaseLabel(phase)} · Auto` : phaseLabel(phase)}
        </span>
      </button>

      {open && (
        <div
          className={styles.menu}
          role="menu"
          aria-label={buttonTitle}>
          <div className={styles.menuHeader}>{buttonTitle}</div>

          <button
            type="button"
            role="menuitemradio"
            aria-checked={choice === 'auto'}
            className={`${styles.item} ${choice === 'auto' ? styles.itemActive : ''}`}
            onClick={() => handleSelect('auto')}>
            <span className={styles.autoSwatch} aria-hidden="true" />
            <span className={styles.itemText}>
              <span className={styles.itemTitle}>{autoLabel}</span>
              <span className={styles.itemSub}>{autoSub}</span>
            </span>
            {choice === 'auto' && <span className={styles.check}>✓</span>}
          </button>

          <div className={styles.divider} role="separator" />

          {PHASE_ORDER.map((id) => {
            const spec = PHASE_SPECS[id];
            const active = choice === id;
            return (
              <button
                key={id}
                type="button"
                role="menuitemradio"
                aria-checked={active}
                className={`${styles.item} ${active ? styles.itemActive : ''}`}
                onClick={() => handleSelect(id)}>
                <span
                  className={styles.swatch}
                  style={{background: spec.ground, borderColor: spec.accent}}>
                  <span
                    className={styles.swatchDot}
                    style={{background: spec.accent}}
                  />
                </span>
                <span className={styles.itemText}>
                  <span className={styles.itemTitle}>{phaseLabel(id)}</span>
                  <span className={styles.itemSub}>{phaseSubtitle(id)}</span>
                </span>
                {active && <span className={styles.check}>✓</span>}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
