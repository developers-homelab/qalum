import React from 'react';
import {translate} from '@docusaurus/Translate';
import {
  useDaylight,
  PHASE_ORDER,
  PHASE_SPECS,
  type DaylightPhase,
} from '../theme/daylight';
import styles from './FourTimePalettePreview.module.css';

function getPhaseName(id: DaylightPhase): string {
  switch (id) {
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

function getPhaseDesc(id: DaylightPhase): string {
  switch (id) {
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

export default function FourTimePalettePreview(): React.ReactElement {
  const {phase, selectChoice} = useDaylight();

  return (
    <div className={styles.grid}>
      {PHASE_ORDER.map((id) => {
        const spec = PHASE_SPECS[id];
        const active = phase === id;
        const chips = [
          {label: 'ground', hex: spec.ground},
          {label: 'surface', hex: spec.surface},
          {label: 'nav', hex: spec.nav},
          {label: 'accent', hex: spec.accent},
          {label: 'brass', hex: spec.brass},
          {label: 'ok', hex: spec.ok},
          {label: 'danger', hex: spec.danger},
        ];
        return (
          <button
            key={id}
            type="button"
            className={`${styles.card} ${active ? styles.cardActive : ''}`}
            onClick={() => selectChoice(id)}
            style={{
              background: spec.ground,
              color: spec.text,
              borderColor: active ? spec.accent : spec.nav,
            }}>
            <div className={styles.cardHeader}>
              <div>
                <div className={styles.cardTitle}>
                  {getPhaseName(id)} <code>{id}</code>
                </div>
                <div className={styles.cardSub}>{getPhaseDesc(id)}</div>
              </div>
              <span
                className={styles.badge}
                style={{
                  background: spec.accent,
                  color: spec.scheme === 'dark' ? '#131624' : '#ffffff',
                }}>
                {spec.timeRange}
              </span>
            </div>
            <div className={styles.swatches}>
              {chips.map((chip) => (
                <div key={chip.label} className={styles.chip}>
                  <span
                    className={styles.chipColor}
                    style={{background: chip.hex}}
                  />
                  <span className={styles.chipLabel}>{chip.label}</span>
                  <code className={styles.chipHex}>{chip.hex}</code>
                </div>
              ))}
            </div>
          </button>
        );
      })}
    </div>
  );
}
