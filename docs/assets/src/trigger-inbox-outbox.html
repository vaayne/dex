<div style="max-width: 1140px; box-sizing: border-box; position: relative;">
  <style>
    .dex-pipe-en { background: #f8fafc; padding: 24px; color: #1f2937; }
    .dex-pipe-en-title { margin: 0 0 4px; text-align: center; font-size: 24px; font-weight: 700; }
    .dex-pipe-en-sub { margin: 0 0 16px; text-align: center; font-size: 13px; color: #676f7e; }
    .dex-pipe-en-io { display: grid; grid-template-columns: repeat(6, 1fr); gap: 7px; margin-bottom: 14px; }
    .dex-pipe-en-src { padding: 8px 6px; text-align: center; font-size: 11px; font-weight: 600; background: #ffffff; border: 1px dashed #5b6b8c; border-radius: 4px; line-height: 1.25; }
    .dex-pipe-en-src small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-pipe-en-row { display: flex; align-items: stretch; gap: 0; }
    .dex-pipe-en-stage { flex: 1; padding: 12px; border-radius: 6px; background: #eef2fb; border: 1px solid #5b6b8c; display: flex; flex-direction: column; }
    .dex-pipe-en-stage.s1 { background: #d9e3f4; border-color: #265aac; }
    .dex-pipe-en-stage.s2 { background: #d4eded; }
    .dex-pipe-en-stage.s3 { background: #e5defb; }
    .dex-pipe-en-stage.s4 { background: #daeedd; border-color: #265aac; }
    .dex-pipe-en-num { display: inline-flex; align-items: center; justify-content: center; width: 20px; height: 20px; border-radius: 50%; background: #2b66c4; color: #ffffff; font-size: 11px; font-weight: 700; margin-right: 6px; }
    .dex-pipe-en-head { font-size: 11px; font-weight: 700; letter-spacing: 0.08em; text-transform: uppercase; margin-bottom: 10px; }
    .dex-pipe-en-item { padding: 7px 8px; margin-bottom: 6px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11px; font-weight: 600; line-height: 1.3; }
    .dex-pipe-en-item:last-child { margin-bottom: 0; }
    .dex-pipe-en-item small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-pipe-en-item.exit { border-style: dashed; color: #676f7e; margin-top: auto; }
    .dex-pipe-en-arrow { display: flex; align-items: center; justify-content: center; width: 28px; flex-shrink: 0; font-size: 18px; font-weight: 700; color: #5b6b8c; }
    .dex-pipe-en-rules { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; margin-top: 14px; }
    .dex-pipe-en-rule { padding: 9px 10px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; text-align: center; }
    .dex-pipe-en-rule b { display: block; font-size: 12px; color: #265aac; margin-bottom: 2px; }
    .dex-pipe-en-rule span { font-size: 10px; color: #676f7e; line-height: 1.3; display: block; }
    .dex-pipe-en-note { margin: 10px 0 0; font-size: 10.5px; color: #676f7e; text-align: center; }
  </style>
  <section class="dex-pipe-en">
    <h1 class="dex-pipe-en-title">
      Trigger → Inbox → Execution → Outbox Pipeline
    </h1>
    <p class="dex-pipe-en-sub">
      Six trigger sources converge into one durable Session Inbox, then fan out by origin and explicit tools at settlement
    </p>
    <div class="dex-pipe-en-io">
      <div class="dex-pipe-en-src">
        Web UI<small>message → any Session</small>
      </div>
      <div class="dex-pipe-en-src">
        Chat Channels<small>message → Main</small>
      </div>
      <div class="dex-pipe-en-src">
        Event Sources<small>Event → Task / hold</small>
      </div>
      <div class="dex-pipe-en-src">
        Scheduler<small>Auto / Monitor / Dream</small>
      </div>
      <div class="dex-pipe-en-src">
        Processes<small>wake → owning Session</small>
      </div>
      <div class="dex-pipe-en-src">
        Child Sessions<small>session_result → parent</small>
      </div>
    </div>
    <div class="dex-pipe-en-row">
      <div class="dex-pipe-en-stage s1">
        <div class="dex-pipe-en-head">
          <span class="dex-pipe-en-num">1</span>Intake &amp; Route
        </div>
        <div class="dex-pipe-en-item">
          Channel Webhook Queue<small>Verifies pairing &amp; dedupes by source_key</small>
        </div>
        <div class="dex-pipe-en-item">
          Event &amp; Task Ledger<small>Routes Event to Task &amp; coalesces task_wake</small>
        </div>
        <div class="dex-pipe-en-item">
          Scheduler &amp; Preflight<small>Checks Automation / Monitor due rows &amp; Runner</small>
        </div>
        <div class="dex-pipe-en-item exit">
          Exit: event_holds / skip<small>Unmatched Event → Board; bad Runner → skip</small>
        </div>
      </div>
      <div class="dex-pipe-en-arrow">→</div>
      <div class="dex-pipe-en-stage s2">
        <div class="dex-pipe-en-head">
          <span class="dex-pipe-en-num">2</span>Session Inbox
        </div>
        <div class="dex-pipe-en-item">
          submissions (control.sqlite)<small>Commits intent, origin, producer, reply peer</small>
        </div>
        <div class="dex-pipe-en-item">
          Four Input Kinds<small>message · wake · task_wake · session_result</small>
        </div>
        <div class="dex-pipe-en-item">
          Per-Session Delivery Gate<small>Serializes FIFO order &amp; retries admission</small>
        </div>
        <div class="dex-pipe-en-item exit">
          Exit: Withdraw / Archived<small>Aborted before placement; no Outbox reply</small>
        </div>
      </div>
      <div class="dex-pipe-en-arrow">→</div>
      <div class="dex-pipe-en-stage s3">
        <div class="dex-pipe-en-head">
          <span class="dex-pipe-en-num">3</span>Native Execution
        </div>
        <div class="dex-pipe-en-item">
          PiG Admission (pi.inbox)<small>Stable request_id; control marks admitted_at</small>
        </div>
        <div class="dex-pipe-en-item">
          QueueAll Turn Loop<small>Model + scoped tools + Session Runner</small>
        </div>
        <div class="dex-pipe-en-item">
          Live SSE Projection<small>Streams snapshot / item / append to Web</small>
        </div>
        <div class="dex-pipe-en-item exit">
          Exit: Stop / Cancel<small>Ends active run; clears queued work on cancel</small>
        </div>
      </div>
      <div class="dex-pipe-en-arrow">→</div>
      <div class="dex-pipe-en-stage s4">
        <div class="dex-pipe-en-head">
          <span class="dex-pipe-en-num">4</span>Settle &amp; Outbox
        </div>
        <div class="dex-pipe-en-item">
          Channel Reply Outbox<small>Auto-queued only if last user input was Channel</small>
        </div>
        <div class="dex-pipe-en-item">
          Explicit notify_user<small>Required for System turns, wakes &amp; child results</small>
        </div>
        <div class="dex-pipe-en-item">
          Board &amp; Parent Effects<small>Questions, Automation results, child session_result</small>
        </div>
        <div class="dex-pipe-en-item exit">
          Silent System Turns<small>Web replies &amp; quiet wakes stay in transcript</small>
        </div>
      </div>
    </div>
    <div class="dex-pipe-en-rules">
      <div class="dex-pipe-en-rule">
        <b>Reply Route Rule</b><span>Last user input in native order picks Channel vs Web</span>
      </div>
      <div class="dex-pipe-en-rule">
        <b>Zero-Noise System Turns</b><span>Wakes &amp; child results never auto-message Channels</span>
      </div>
      <div class="dex-pipe-en-rule">
        <b>Ordered Outbox</b><span>Per-peer FIFO, frozen payload, at-least-once retry</span>
      </div>
      <div class="dex-pipe-en-rule">
        <b>Atomic Settlement</b><span>Receipt, Outbox, Question &amp; Run commit in one TX</span>
      </div>
    </div>
    <p class="dex-pipe-en-note">
      Dashed boxes at the bottom of each stage mark terminal exits or silent paths.
    </p>
  </section>
</div>
