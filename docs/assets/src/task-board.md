<div style="max-width: 1140px; box-sizing: border-box; position: relative;">
  <style>
    .dex-board-en { background: #f8fafc; padding: 24px; color: #1f2937; }
    .dex-board-en-title { margin: 0 0 4px; text-align: center; font-size: 24px; font-weight: 700; }
    .dex-board-en-sub { margin: 0 0 16px; text-align: center; font-size: 13px; color: #676f7e; }
    .dex-board-en-global { padding: 12px 14px; border-radius: 6px; background: #dfe5fb; border: 2px solid #265aac; margin-bottom: 12px; }
    .dex-board-en-ghead { display: flex; align-items: baseline; gap: 8px; margin-bottom: 9px; }
    .dex-board-en-gname { font-size: 11.5px; font-weight: 700; letter-spacing: 0.09em; text-transform: uppercase; }
    .dex-board-en-gnote { font-size: 10.5px; color: #676f7e; }
    .dex-board-en-ggrid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; }
    .dex-board-en-card { padding: 8px 9px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11px; font-weight: 600; line-height: 1.3; text-align: center; }
    .dex-board-en-card small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-board-en-bots { display: grid; grid-template-columns: 1.35fr 1fr; gap: 12px; margin-bottom: 12px; }
    .dex-board-en-bot { padding: 12px; border-radius: 6px; background: #eef2fb; border: 1px solid #5b6b8c; }
    .dex-board-en-bhead { display: flex; align-items: center; gap: 8px; margin-bottom: 10px; }
    .dex-board-en-bname { font-size: 12px; font-weight: 700; letter-spacing: 0.06em; text-transform: uppercase; }
    .dex-board-en-bmeta { font-size: 10.5px; color: #676f7e; }
    .dex-board-en-badge { margin-left: auto; font-size: 10px; font-weight: 700; padding: 2px 8px; border-radius: 10px; background: #daeedd; color: #1f7a33; }
    .dex-board-en-badge.rev { background: #fdeedc; color: #8a5a00; }
    .dex-board-en-zones { display: grid; gap: 8px; }
    .dex-board-en-zones.c3 { grid-template-columns: repeat(3, 1fr); }
    .dex-board-en-zones.c2 { grid-template-columns: repeat(2, 1fr); }
    .dex-board-en-zone { padding: 9px; border-radius: 4px; background: #ffffff; border: 1px dashed #5b6b8c; }
    .dex-board-en-zhead { font-size: 10px; font-weight: 700; letter-spacing: 0.08em; text-transform: uppercase; color: #676f7e; margin-bottom: 7px; text-align: center; }
    .dex-board-en-stack { display: grid; gap: 5px; }
    .dex-board-en-node { padding: 6px 7px; font-size: 11px; font-weight: 600; line-height: 1.25; background: #eef2fb; border: 1px solid #5b6b8c; border-radius: 3px; text-align: center; }
    .dex-board-en-node.pri { background: #d9e3f4; border-color: #265aac; }
    .dex-board-en-node small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-board-en-rules { padding: 11px 14px; border-radius: 6px; background: #ffffff; border: 1px dashed #5b6b8c; }
    .dex-board-en-rhead { font-size: 10.5px; font-weight: 700; letter-spacing: 0.1em; text-transform: uppercase; color: #676f7e; margin-bottom: 8px; }
    .dex-board-en-rgrid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; }
    .dex-board-en-chip { padding: 7px 8px; font-size: 10.5px; line-height: 1.3; text-align: center; background: #f8fafc; border: 1px solid #5b6b8c; border-radius: 3px; }
    .dex-board-en-chip b { display: block; font-size: 11px; color: #1f2937; margin-bottom: 2px; }
    .dex-board-en-note { margin: 10px 0 0; font-size: 10.5px; color: #676f7e; text-align: center; }
  </style>
  <section class="dex-board-en">
    <h1 class="dex-board-en-title">
      Multi-Bot Delegation &amp; Board Collaboration
    </h1>
    <p class="dex-board-en-sub">
      Board is the shared state ledger across Bots; Sessions own execution, and coalesced wakes bridge them
    </p>
    <div class="dex-board-en-global">
      <div class="dex-board-en-ghead">
        <span class="dex-board-en-gname">Global Board (/board) — Shared Across All Active Bots</span><span class="dex-board-en-gnote">Owner triage, task ledger, and cross-bot coordination</span>
      </div>
      <div class="dex-board-en-ggrid">
        <div class="dex-board-en-card">
          Task Ledger (T-N)<small>tasks + append-only task_entries + dependencies</small>
        </div>
        <div class="dex-board-en-card">
          Needs You<small>Active questions, Owner reviews, missing models</small>
        </div>
        <div class="dex-board-en-card">
          Held Events<small>Unmatched / multi-task Source events (event_holds)</small>
        </div>
        <div class="dex-board-en-card">
          Automation Updates<small>Unhandled failed or non-duplicate changed runs</small>
        </div>
      </div>
    </div>
    <div class="dex-board-en-bots">
      <div class="dex-board-en-bot">
        <div class="dex-board-en-bhead">
          <span class="dex-board-en-bname">Bot A</span><span class="dex-board-en-bmeta">owns state.sqlite + default Runner</span><span class="dex-board-en-badge">Assignee</span>
        </div>
        <div class="dex-board-en-zones c3">
          <div class="dex-board-en-zone">
            <div class="dex-board-en-zhead">Main (Front Desk)</div>
            <div class="dex-board-en-stack">
              <div class="dex-board-en-node pri">
                Web + Channels<small>Short replies &amp; triage</small>
              </div>
              <div class="dex-board-en-node">
                task_update / split<small>Receives coalesced task_wake</small>
              </div>
              <div class="dex-board-en-node">
                ask_user<small>1 active question per Session</small>
              </div>
            </div>
          </div>
          <div class="dex-board-en-zone">
            <div class="dex-board-en-zhead">Child Sessions</div>
            <div class="dex-board-en-stack">
              <div class="dex-board-en-node pri">
                Parallel Workers<small>session_new / session_fork</small>
              </div>
              <div class="dex-board-en-node">
                session_report<small>Sends session_result to parent</small>
              </div>
              <div class="dex-board-en-node">
                Scoped Tools<small>No child spawn or ask_user</small>
              </div>
            </div>
          </div>
          <div class="dex-board-en-zone">
            <div class="dex-board-en-zhead">Background</div>
            <div class="dex-board-en-stack">
              <div class="dex-board-en-node">
                Automations<small>automation_report → Updates</small>
              </div>
              <div class="dex-board-en-node">
                Monitors &amp; Process<small>wake → owning Session</small>
              </div>
              <div class="dex-board-en-node">
                Dream (Hidden)<small>24h memory consolidation</small>
              </div>
            </div>
          </div>
        </div>
      </div>
      <div class="dex-board-en-bot">
        <div class="dex-board-en-bhead">
          <span class="dex-board-en-bname">Bot B</span><span class="dex-board-en-bmeta">own model, skills &amp; memory</span><span class="dex-board-en-badge rev">Collaborator / Reviewer</span>
        </div>
        <div class="dex-board-en-zones c2">
          <div class="dex-board-en-zone">
            <div class="dex-board-en-zhead">Main (Reviewer)</div>
            <div class="dex-board-en-stack">
              <div class="dex-board-en-node pri">
                task_review<small>Woken by review task_wake</small>
              </div>
              <div class="dex-board-en-node">
                Approve / Request<small>Changes wake Bot A Main</small>
              </div>
            </div>
          </div>
          <div class="dex-board-en-zone">
            <div class="dex-board-en-zhead">Cross-Bot Child</div>
            <div class="dex-board-en-stack">
              <div class="dex-board-en-node pri">
                Spawned by Bot A<small>Runs with Bot B settings</small>
              </div>
              <div class="dex-board-en-node">
                session_result<small>Reports directly to Bot A Main</small>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
    <div class="dex-board-en-rules">
      <div class="dex-board-en-rhead">
        Collaboration &amp; Authority Invariants
      </div>
      <div class="dex-board-en-rgrid">
        <div class="dex-board-en-chip">
          <b>Coalesced task_wake</b>At most 1 pending wake per Main; carries pointers only (reads via task_read)
        </div>
        <div class="dex-board-en-chip">
          <b>Session ≠ Task</b>A Task links Sessions across Bots but never owns execution or transfers control
        </div>
        <div class="dex-board-en-chip">
          <b>Strict Child Scope</b>A linked Child can only read/post its own Task and never grants Main access
        </div>
        <div class="dex-board-en-chip">
          <b>Trust Boundaries</b>External Source text stays metadata-only; model cannot escalate privileges
        </div>
      </div>
    </div>
    <p class="dex-board-en-note">
      Solid border = Bot / Board ownership boundary. Dashed border = Session execution scope inside a Bot.
    </p>
  </section>
</div>
