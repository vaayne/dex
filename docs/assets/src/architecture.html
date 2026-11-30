<div style="max-width: 1120px; box-sizing: border-box; position: relative;">
  <style>
    .dex-bnd-en { background: #f8fafc; padding: 24px; color: #1f2937; }
    .dex-bnd-en-title { margin: 0 0 4px; text-align: center; font-size: 24px; font-weight: 700; }
    .dex-bnd-en-sub { margin: 0 0 18px; text-align: center; font-size: 13px; color: #676f7e; }
    .dex-bnd-en-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; margin-bottom: 14px; }
    .dex-bnd-en-panel { padding: 14px; border-radius: 6px; border: 2px solid #5b6b8c; display: flex; flex-direction: column; gap: 10px; }
    .dex-bnd-en-panel.ctrl { background: #d4eded; border-color: #265aac; }
    .dex-bnd-en-panel.exec { background: #e5defb; border-color: #5b6b8c; }
    .dex-bnd-en-phead { display: flex; align-items: baseline; justify-content: space-between; gap: 8px; }
    .dex-bnd-en-pname { font-size: 13px; font-weight: 700; letter-spacing: 0.06em; text-transform: uppercase; }
    .dex-bnd-en-ptag { font-size: 10px; font-weight: 700; padding: 2px 8px; border-radius: 10px; background: #ffffff; border: 1px solid #5b6b8c; color: #265aac; }
    .dex-bnd-en-items { display: grid; grid-template-columns: repeat(2, 1fr); gap: 8px; }
    .dex-bnd-en-box { padding: 9px 10px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11.5px; font-weight: 600; line-height: 1.3; }
    .dex-bnd-en-box small { display: block; font-size: 10px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-bnd-en-db { padding: 10px 12px; background: #daeedd; border: 2px solid #265aac; border-radius: 5px; font-size: 12px; font-weight: 700; text-align: center; margin-top: auto; }
    .dex-bnd-en-db small { display: block; font-size: 10px; font-weight: 400; color: #1f2937; margin-top: 2px; }
    .dex-bnd-en-bridge { padding: 8px 14px; margin-bottom: 14px; border-radius: 5px; background: #dfe5fb; border: 1px solid #265aac; text-align: center; font-size: 11.5px; font-weight: 600; }
    .dex-bnd-en-bridge span { font-weight: 400; color: #676f7e; }
    .dex-bnd-en-bottom { display: grid; grid-template-columns: 1fr 1.35fr; gap: 14px; }
    .dex-bnd-en-strip { padding: 12px 14px; border-radius: 6px; border: 1px solid #5b6b8c; }
    .dex-bnd-en-strip.deliv { background: #d9e3f4; }
    .dex-bnd-en-strip.run { background: #e7e1dc; }
    .dex-bnd-en-shead { font-size: 11px; font-weight: 700; letter-spacing: 0.08em; text-transform: uppercase; margin-bottom: 8px; }
    .dex-bnd-en-sgrid { display: grid; gap: 7px; }
    .dex-bnd-en-sgrid.c2 { grid-template-columns: repeat(2, 1fr); }
    .dex-bnd-en-sgrid.c4 { grid-template-columns: repeat(4, 1fr); }
    .dex-bnd-en-chip { padding: 7px 8px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11px; font-weight: 600; text-align: center; line-height: 1.25; }
    .dex-bnd-en-chip small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
  </style>
  <section class="dex-bnd-en">
    <h1 class="dex-bnd-en-title">
      Dex Core Architecture: Three Hard Boundaries
    </h1>
    <p class="dex-bnd-en-sub">
      One Go process (cmd/dex), separated cleanly by data ownership, delivery decoupling, and execution host
    </p>
    <div class="dex-bnd-en-grid">
      <div class="dex-bnd-en-panel ctrl">
        <div class="dex-bnd-en-phead">
          <span class="dex-bnd-en-pname">Control Plane (Business)</span><span class="dex-bnd-en-ptag">Boundary 1A</span>
        </div>
        <div class="dex-bnd-en-items">
          <div class="dex-bnd-en-box">
            Bots &amp; Settings<small>Models, instructions, channels, vault</small>
          </div>
          <div class="dex-bnd-en-box">
            Session &amp; Inbox<small>submissions receipts, gates, settle</small>
          </div>
          <div class="dex-bnd-en-box">
            Board &amp; Tasks<small>Task ledger, event_holds, task_wake</small>
          </div>
          <div class="dex-bnd-en-box">
            Scheduler &amp; QA<small>Automations, Monitors, ask_user</small>
          </div>
        </div>
        <div class="dex-bnd-en-db">
          control.sqlite<small>Single source of truth for all business state, receipts, Board, and Outbox</small>
        </div>
      </div>
      <div class="dex-bnd-en-panel exec">
        <div class="dex-bnd-en-phead">
          <span class="dex-bnd-en-pname">Execution Plane (internal/engine)</span><span class="dex-bnd-en-ptag">Boundary 1B</span>
        </div>
        <div class="dex-bnd-en-items">
          <div class="dex-bnd-en-box">
            PiG Harness (1 / Bot)<small>QueueAll turns, retries, transcripts</small>
          </div>
          <div class="dex-bnd-en-box">
            Models &amp; ACP CLI<small>Built-in, custom, fallback, local ACP</small>
          </div>
          <div class="dex-bnd-en-box">
            Tools, Skills &amp; MCP<small>Scoped per Main / Child / Automation</small>
          </div>
          <div class="dex-bnd-en-box">
            memory/ Git Repo<small>Shared MEMORY.md + per-Bot memory</small>
          </div>
        </div>
        <div class="dex-bnd-en-db">
          agents/&lt;id&gt;/state.sqlite<small>Engine-only store: pi.inbox, runs, transcripts, tool calls (business never opens it)</small>
        </div>
      </div>
    </div>
    <div class="dex-bnd-en-bridge">
      Contract Across Boundary 1: <span>Control calls Engine via typed Go APIs with stable request_id — two stores never share a transaction.</span>
    </div>
    <div class="dex-bnd-en-bottom">
      <div class="dex-bnd-en-strip deliv">
        <div class="dex-bnd-en-shead">Boundary 2 · Decoupled Delivery</div>
        <div class="dex-bnd-en-sgrid c2">
          <div class="dex-bnd-en-chip">
            Live SSE Hub<small>Direct Engine watch → Web UI</small>
          </div>
          <div class="dex-bnd-en-chip">
            Outbox Senders<small>Ordered per-peer Channel retry</small>
          </div>
        </div>
      </div>
      <div class="dex-bnd-en-strip run">
        <div class="dex-bnd-en-shead">
          Boundary 3 · Session Runner (Vault / Memory / MCP stay on Control Host)
        </div>
        <div class="dex-bnd-en-sgrid c4">
          <div class="dex-bnd-en-chip">Local<small>POSIX Setsid</small></div>
          <div class="dex-bnd-en-chip">SSH<small>Shared tunnel</small></div>
          <div class="dex-bnd-en-chip">dex-agent<small>Reverse WS</small></div>
          <div class="dex-bnd-en-chip">E2B<small>Sandbox VM</small></div>
        </div>
      </div>
    </div>
  </section>
</div>
