<div style="max-width: 1140px; box-sizing: border-box; position: relative;">
  <style>
    .dex-arch-en { background: #f8fafc; padding: 24px; color: #1f2937; }
    .dex-arch-en-title { margin: 0 0 4px; text-align: center; font-size: 24px; font-weight: 700; }
    .dex-arch-en-sub { margin: 0 0 18px; text-align: center; font-size: 13px; color: #676f7e; }
    .dex-arch-en-body { display: grid; grid-template-columns: 205px 1fr 205px; gap: 12px; align-items: stretch; }
    .dex-arch-en-wing { display: flex; flex-direction: column; padding: 12px; border-radius: 6px; background: #dfe5fb; border: 2px solid #334155; }
    .dex-arch-en-wing-head { font-size: 11px; font-weight: 700; letter-spacing: 0.1em; text-transform: uppercase; text-align: center; padding-bottom: 8px; margin-bottom: 10px; border-bottom: 1px solid #5b6b8c; }
    .dex-arch-en-wing-items { display: grid; gap: 8px; flex: 1; align-content: start; }
    .dex-arch-en-wing-item { padding: 8px 9px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 12px; font-weight: 600; line-height: 1.3; text-align: center; }
    .dex-arch-en-wing-item small { display: block; font-size: 10px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-arch-en-wing-foot { margin-top: 10px; padding-top: 8px; border-top: 1px solid #5b6b8c; font-size: 10px; color: #676f7e; text-align: center; line-height: 1.35; }
    .dex-arch-en-core { display: grid; gap: 8px; align-content: stretch; }
    .dex-arch-en-layer { padding: 10px 12px; border-radius: 5px; border: 1px solid #5b6b8c; }
    .dex-arch-en-layer.entry { background: #d9e3f4; }
    .dex-arch-en-layer.ctrl { background: #d4eded; }
    .dex-arch-en-layer.exec { background: #e5defb; }
    .dex-arch-en-layer.data { background: #daeedd; }
    .dex-arch-en-layer.run { background: #e7e1dc; }
    .dex-arch-en-head { display: flex; align-items: baseline; gap: 8px; margin-bottom: 8px; }
    .dex-arch-en-name { font-size: 11px; font-weight: 700; letter-spacing: 0.1em; text-transform: uppercase; }
    .dex-arch-en-note { font-size: 10px; color: #676f7e; }
    .dex-arch-en-grid { display: grid; gap: 6px; }
    .dex-arch-en-grid.c3 { grid-template-columns: repeat(3, 1fr); }
    .dex-arch-en-grid.c4 { grid-template-columns: repeat(4, 1fr); }
    .dex-arch-en-box { padding: 7px 8px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11px; font-weight: 600; line-height: 1.3; text-align: center; }
    .dex-arch-en-box small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-arch-en-box.hi { border: 2px solid #265aac; }
    .dex-arch-en-foot { margin-top: 12px; display: flex; align-items: center; gap: 10px; justify-content: center; font-size: 11px; color: #676f7e; }
    .dex-arch-en-foot i { display: block; flex: 0 0 70px; height: 0; border-top: 2px solid #334155; }
  </style>
  <section class="dex-arch-en">
    <h1 class="dex-arch-en-title">Dex Runtime Architecture</h1>
    <p class="dex-arch-en-sub">
      One Go process (cmd/dex) with five stacked layers, dual-SQLite ownership, and two cross-cutting rails
    </p>
    <div class="dex-arch-en-body">
      <aside class="dex-arch-en-wing">
        <div class="dex-arch-en-wing-head">Delivery &amp; Realtime</div>
        <div class="dex-arch-en-wing-items">
          <div class="dex-arch-en-wing-item">
            Live SSE Hub<small>Engine transcript watch (snapshot / item / append / run)</small>
          </div>
          <div class="dex-arch-en-wing-item">
            Channel Senders<small>Ordered per-peer Outbox delivery with retry backoff</small>
          </div>
          <div class="dex-arch-en-wing-item">
            Webhook Queue<small>Inbound channel buffer &amp; dedupe</small>
          </div>
          <div class="dex-arch-en-wing-item">
            Web Notifications<small>Explicit notify_user stream in web_notifications</small>
          </div>
        </div>
        <div class="dex-arch-en-wing-foot">
          Decoupled from model execution; slow clients never block a run.
        </div>
      </aside>
      <div class="dex-arch-en-core">
        <div class="dex-arch-en-layer entry">
          <div class="dex-arch-en-head">
            <span class="dex-arch-en-name">1. Triggers &amp; Entry</span><span class="dex-arch-en-note">all inputs converge into durable Session submissions</span>
          </div>
          <div class="dex-arch-en-grid c4">
            <div class="dex-arch-en-box">
              Web / Native UI<small>HTTP API &amp; local bridge</small>
            </div>
            <div class="dex-arch-en-box">
              Chat Channels<small>Telegram / Feishu / WeChat</small>
            </div>
            <div class="dex-arch-en-box">
              Event Sources<small>GitHub / Webhook / Email</small>
            </div>
            <div class="dex-arch-en-box">
              Scheduler &amp; Internal<small>Automations / Monitors / Dreams</small>
            </div>
          </div>
        </div>
        <div class="dex-arch-en-layer ctrl">
          <div class="dex-arch-en-head">
            <span class="dex-arch-en-name">2. Control Plane</span><span class="dex-arch-en-note">business state, routing, authorization, and settlement</span>
          </div>
          <div class="dex-arch-en-grid c4">
            <div class="dex-arch-en-box">
              Bot &amp; Settings<small>models, instructions, channels</small>
            </div>
            <div class="dex-arch-en-box hi">
              Session &amp; Inbox<small>submissions, admission, settle</small>
            </div>
            <div class="dex-arch-en-box">
              Board &amp; Tasks<small>Task ledger, event_holds, wakes</small>
            </div>
            <div class="dex-arch-en-box">
              Automations &amp; QA<small>runs, results, ask_user</small>
            </div>
          </div>
        </div>
        <div class="dex-arch-en-layer exec">
          <div class="dex-arch-en-head">
            <span class="dex-arch-en-name">3. Execution Plane (internal/engine)</span><span class="dex-arch-en-note">one PiG Harness per open Bot; typed Go calls only</span>
          </div>
          <div class="dex-arch-en-grid c3">
            <div class="dex-arch-en-box hi">
              PiG Harness &amp; pi.inbox<small>QueueAll turns, transcripts, retries</small>
            </div>
            <div class="dex-arch-en-box">
              Model Catalog &amp; ACP<small>built-in, custom, fallback, local CLI</small>
            </div>
            <div class="dex-arch-en-box">
              Tools, Skills &amp; MCP<small>scoped per Main / Child / Automation</small>
            </div>
          </div>
        </div>
        <div class="dex-arch-en-layer data">
          <div class="dex-arch-en-head">
            <span class="dex-arch-en-name">4. Data &amp; Memory</span><span class="dex-arch-en-note">strict data ownership across two SQLite stores and Git memory</span>
          </div>
          <div class="dex-arch-en-grid c3">
            <div class="dex-arch-en-box hi">
              control.sqlite<small>Bots, Sessions, submissions, Tasks, Outbox</small>
            </div>
            <div class="dex-arch-en-box hi">
              agents/&lt;id&gt;/state.sqlite<small>Engine-only: pi.inbox, runs, transcripts</small>
            </div>
            <div class="dex-arch-en-box">
              memory/ Git Repo<small>Shared MEMORY.md + per-Bot memory</small>
            </div>
          </div>
        </div>
        <div class="dex-arch-en-layer run">
          <div class="dex-arch-en-head">
            <span class="dex-arch-en-name">5. Runners</span><span class="dex-arch-en-note">Session-level tool execution host; never falls back silently</span>
          </div>
          <div class="dex-arch-en-grid c4">
            <div class="dex-arch-en-box">
              Local Runner<small>control host, POSIX Setsid</small>
            </div>
            <div class="dex-arch-en-box">
              SSH Machine<small>shared SSH, login PATH</small>
            </div>
            <div class="dex-arch-en-box">
              Outbound Machine<small>dex-agent reverse WS RPC</small>
            </div>
            <div class="dex-arch-en-box">
              E2B Sandbox<small>Cloud or local Docker/VM</small>
            </div>
          </div>
        </div>
      </div>
      <aside class="dex-arch-en-wing">
        <div class="dex-arch-en-wing-head">Guarantees &amp; Trust</div>
        <div class="dex-arch-en-wing-items">
          <div class="dex-arch-en-wing-item">
            Dual-DB Boundary<small>Business services never open state.sqlite</small>
          </div>
          <div class="dex-arch-en-wing-item">
            Stable request_id<small>Crash recovery reconciles without duplicate runs</small>
          </div>
          <div class="dex-arch-en-wing-item">
            Control-Host Secrets<small>Vault decryption, MCP &amp; memory stay on host</small>
          </div>
          <div class="dex-arch-en-wing-item">
            Maintenance Gate<small>Quiesces admission for safe upgrades &amp; archive</small>
          </div>
        </div>
        <div class="dex-arch-en-wing-foot">
          Enforced at transaction and admission boundaries across all layers.
        </div>
      </aside>
    </div>
    <div class="dex-arch-en-foot">
      <i></i><span>Left and right rails span the full process lifecycle; blue-bordered boxes mark the core durable path</span><i></i>
    </div>
  </section>
</div>
