import React from 'react';
import Link from '@docusaurus/Link';
import useBaseUrl from '@docusaurus/useBaseUrl';
import Translate, {translate} from '@docusaurus/Translate';
import Layout from '@theme/Layout';
import {
  useDaylight,
  PHASE_ORDER,
  PHASE_SPECS,
  type DaylightPhase,
} from '../theme/daylight';
import styles from './index.module.css';

interface PortalCard {
  id: string;
  tag: React.ReactNode;
  title: React.ReactNode;
  description: React.ReactNode;
  to: string;
}

function getPhaseLabel(id: DaylightPhase): string {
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

function BurrowScene({phase}: {phase: DaylightPhase}) {
  const backdropUrl = useBaseUrl(`/img/burrow/${phase}-backdrop.webp`);
  const pangolinUrl = useBaseUrl(`/img/burrow/${phase}-pangolin.webp`);
  const altText = translate({
    id: 'homepage.burrow.alt',
    message: 'Qalum 台灣穿山甲四時巢穴插畫',
  });

  return (
    <div className={styles.burrowFrame}>
      <img
        src={backdropUrl}
        alt=""
        aria-hidden="true"
        className={styles.burrowBackdrop}
      />
      <img
        src={pangolinUrl}
        alt={altText}
        className={styles.burrowPangolin}
      />
    </div>
  );
}

function HomeContent(): React.ReactElement {
  const {choice, phase, selectChoice} = useDaylight();

  const cards: PortalCard[] = [
    {
      id: 'start',
      tag: <Translate id="homepage.card.start.tag">第一次使用</Translate>,
      title: (
        <Translate id="homepage.card.start.title">
          5 分鐘開啟你的第一條通道
        </Translate>
      ),
      description: (
        <Translate id="homepage.card.start.desc">
          不用先背設定檔！跟著三個步驟完成安裝、核准電腦並取得公開網址，立刻把本機網站分享出去。
        </Translate>
      ),
      to: '/docs/getting-started/what-is-qalum',
    },
    {
      id: 'desktop',
      tag: <Translate id="homepage.card.desktop.tag">圖形介面</Translate>,
      title: (
        <Translate id="homepage.card.desktop.title">
          用 Qalum Desktop 輕鬆點選操作
        </Translate>
      ),
      description: (
        <Translate id="homepage.card.desktop.desc">
          不想記指令？透過跨平台原生桌面視窗一鍵開關通道、查看日誌、管理資料夾與連線組，並自由切換四時外觀。
        </Translate>
      ),
      to: '/docs/desktop/getting-started',
    },
    {
      id: 'cli',
      tag: <Translate id="homepage.card.cli.tag">終端機工作流</Translate>,
      title: (
        <Translate id="homepage.card.cli.title">
          CLI 指令與日常除錯技巧
        </Translate>
      ),
      description: (
        <Translate id="homepage.card.cli.desc">
          依任務分篇：團隊共享目錄層設定、前端換 Port 自動跟上、Webhook 檢視重播、遠端控制與 CI 自動化。
        </Translate>
      ),
      to: '/docs/cli/tunnels',
    },
    {
      id: 'compose',
      tag: <Translate id="homepage.card.compose.tag">多服務同步</Translate>,
      title: (
        <Translate id="homepage.card.compose.title">
          用 Compose 一鍵啟動整組服務
        </Translate>
      ),
      description: (
        <Translate id="homepage.card.compose.desc">
          寫一份 qalum-compose.yaml，讓 API、前端與除錯工具照相依順序一起開、一起關，團隊每個人打開就用。
        </Translate>
      ),
      to: '/docs/compose/guide',
    },
    {
      id: 'server',
      tag: <Translate id="homepage.card.server.tag">系統管理員</Translate>,
      title: (
        <Translate id="homepage.card.server.title">
          架設公司自己的 Qalum Server
        </Translate>
      ),
      description: (
        <Translate id="homepage.card.server.desc">
          從網域與憑證準備、拉取 GitHub 官方映像部署、設定反向代理到串接企業 SSO 與日常備份排錯。
        </Translate>
      ),
      to: '/docs/server/planning',
    },
    {
      id: 'developers',
      tag: <Translate id="homepage.card.developers.tag">進階開發者</Translate>,
      title: (
        <Translate id="homepage.card.developers.title">
          Daemon API 協定與 Plugin 開發
        </Translate>
      ),
      description: (
        <Translate id="homepage.card.developers.desc">
          透過本機 IPC REST API 與 NDJSON 串流整合自動化工具，或遵循官方規範打造自己的 CLI plugin。
        </Translate>
      ),
      to: '/docs/developers/daemon-api-protocol',
    },
  ];

  return (
    <>
      <header className={styles.hero}>
        <div className="container">
          <div className={styles.heroGrid}>
            <div className={styles.heroCopy}>
              <div className={styles.eyebrow}>
                <span className={styles.versionBadge}>v0.9</span>
                <Translate id="homepage.eyebrow">
                  布農語：台灣穿山甲 · 開源反向通道
                </Translate>
              </div>
              <h1 className={styles.heroTitle}>
                <Translate id="homepage.hero.title">
                  讓本機服務安全連上世界的操作手冊
                </Translate>
              </h1>
              <p className={styles.heroSubtitle}>
                <Translate id="homepage.hero.subtitle">
                  不論你是剛拿到安裝連結的開發者、想用桌面版一鍵操作的同事，還是負責架設伺服器的管理員，從這裡挑選最適合你的起點。
                </Translate>
              </p>

              <div className={styles.ctaRow}>
                <Link
                  className="button button--primary button--lg"
                  to="/docs/getting-started/what-is-qalum">
                  <Translate id="homepage.cta.start">從新手入門開始</Translate>
                </Link>
                <Link
                  className="button button--secondary button--lg"
                  to="/docs/desktop/getting-started">
                  <Translate id="homepage.cta.desktop">使用桌面版</Translate>
                </Link>
                <Link
                  className="button button--secondary button--lg"
                  to="/docs/server/deploy-docker">
                  <Translate id="homepage.cta.server">架設 Server</Translate>
                </Link>
              </div>

              <div className={styles.phaseBar}>
                <span className={styles.phaseBarLabel}>
                  <Translate id="homepage.phaseBar.label">四時配色：</Translate>
                </span>
                <button
                  type="button"
                  className={`${styles.phasePill} ${
                    choice === 'auto' ? styles.phasePillActive : ''
                  }`}
                  onClick={() => selectChoice('auto')}>
                  <Translate id="qalum.daylight.auto">當地時間</Translate>
                </button>
                {PHASE_ORDER.map((id) => {
                  const spec = PHASE_SPECS[id];
                  const active = choice === id;
                  return (
                    <button
                      key={id}
                      type="button"
                      className={`${styles.phasePill} ${
                        active ? styles.phasePillActive : ''
                      }`}
                      onClick={() => selectChoice(id)}>
                      <span
                        className={styles.phaseDot}
                        style={{
                          background: spec.ground,
                          borderColor: spec.accent,
                        }}
                      />
                      {getPhaseLabel(id)}
                    </button>
                  );
                })}
              </div>
            </div>

            <div className={styles.heroVisual}>
              <BurrowScene phase={phase} />
            </div>
          </div>
        </div>
      </header>

      <main className={styles.main}>
        <section className={styles.archSection}>
          <div className="container">
            <div className={styles.archCard}>
              <div className={styles.archLabel}>
                <Translate id="homepage.arch.label">一句話看懂運作方式</Translate>
              </div>
              <code className={styles.archDiagram}>
                外部瀏覽器 / Webhook ──▶ 公開網址（qalum-server） ──▶ 本機 Qalum（CLI / Desktop / Compose） ──▶ 你的本機服務 localhost:port
              </code>
            </div>
          </div>
        </section>

        <section className={styles.cardsSection}>
          <div className="container">
            <h2 className={styles.sectionTitle}>
              <Translate id="homepage.cards.heading">
                今天你想完成什麼？
              </Translate>
            </h2>
            <div className={styles.cardGrid}>
              {cards.map((card) => (
                <Link key={card.id} to={card.to} className={styles.portalCard}>
                  <span className={styles.cardTag}>{card.tag}</span>
                  <h3 className={styles.cardTitle}>{card.title}</h3>
                  <p className={styles.cardDesc}>{card.description}</p>
                  <span className={styles.cardMore}>
                    <Translate id="homepage.cards.readMore">開始閱讀 →</Translate>
                  </span>
                </Link>
              ))}
            </div>
          </div>
        </section>
      </main>
    </>
  );
}

export default function Home(): React.ReactElement {
  const pageTitle = translate({
    id: 'homepage.title',
    message: 'Qalum 操作手冊',
  });
  const pageDescription = translate({
    id: 'homepage.description',
    message:
      'Qalum 開源反向通道操作手冊：新手入門、桌面版操作、CLI 指令、Compose 連線組、Server 架設與 Daemon API／Plugin 開發指南。',
  });

  return (
    <Layout title={pageTitle} description={pageDescription}>
      <HomeContent />
    </Layout>
  );
}
