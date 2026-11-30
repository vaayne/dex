<div style="max-width: 1120px; box-sizing: border-box; position: relative;">
  <style>
    .dex-cyc-zh { background: #f8fafc; padding: 24px; color: #1f2937; }
    .dex-cyc-zh-title { margin: 0 0 4px; text-align: center; font-size: 24px; font-weight: 700; }
    .dex-cyc-zh-sub { margin: 0 0 14px; text-align: center; font-size: 13px; color: #676f7e; }
    .dex-cyc-zh-sleep { padding: 8px 14px; margin-bottom: 14px; border-radius: 6px; background: #eef2fb; border: 1px dashed #5b6b8c; text-align: center; font-size: 12px; color: #1f2937; }
    .dex-cyc-zh-sleep b { color: #265aac; }
    .dex-cyc-zh-row { display: flex; align-items: stretch; gap: 0; }
    .dex-cyc-zh-step { flex: 1; padding: 13px 12px; border-radius: 6px; border: 1px solid #5b6b8c; display: flex; flex-direction: column; gap: 7px; }
    .dex-cyc-zh-step.s1 { background: #d9e3f4; border-color: #265aac; }
    .dex-cyc-zh-step.s2 { background: #e5defb; }
    .dex-cyc-zh-step.s3 { background: #daeedd; }
    .dex-cyc-zh-step.s4 { background: #d4eded; border-color: #265aac; }
    .dex-cyc-zh-head { display: flex; align-items: center; gap: 7px; font-size: 12px; font-weight: 700; }
    .dex-cyc-zh-num { display: inline-flex; align-items: center; justify-content: center; width: 21px; height: 21px; border-radius: 50%; background: #2b66c4; color: #ffffff; font-size: 11px; font-weight: 700; flex-shrink: 0; }
    .dex-cyc-zh-card { padding: 7px 9px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11.5px; font-weight: 600; line-height: 1.35; }
    .dex-cyc-zh-card small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-cyc-zh-card.quiet { border-style: dashed; color: #676f7e; }
    .dex-cyc-zh-arrow { display: flex; align-items: center; justify-content: center; width: 26px; flex-shrink: 0; font-size: 18px; font-weight: 700; color: #5b6b8c; }
    .dex-cyc-zh-loop { margin: 12px 0 14px; padding: 8px 14px; border-radius: 6px; background: #dfe5fb; border: 1px solid #265aac; text-align: center; font-size: 11.5px; font-weight: 600; color: #1f2937; }
    .dex-cyc-zh-loop span { font-weight: 400; color: #676f7e; }
    .dex-cyc-zh-prims { display: grid; grid-template-columns: repeat(5, 1fr); gap: 8px; }
    .dex-cyc-zh-prim { padding: 9px 9px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; text-align: center; }
    .dex-cyc-zh-prim b { display: block; font-size: 11.5px; color: #265aac; margin-bottom: 3px; }
    .dex-cyc-zh-prim span { display: block; font-size: 10px; color: #676f7e; line-height: 1.35; }
  </style>
  <section class="dex-cyc-zh">
    <h1 class="dex-cyc-zh-title">Dex 的 Always-On 运行闭环</h1>
    <p class="dex-cyc-zh-sub">
      Bot 绝大部分时间处于零 token 休眠状态；仅当 Inbox 收到持久化事件时唤醒 Session 跑一轮，结算后再次休眠
    </p>
    <div class="dex-cyc-zh-sleep">
      <b>休眠 / 空闲 (Sleep)</b> — 无常驻模型循环、零 token 消耗，等待 Session Inbox 出现下一条待处理输入。
    </div>
    <div class="dex-cyc-zh-row">
      <div class="dex-cyc-zh-step s1">
        <div class="dex-cyc-zh-head">
          <span class="dex-cyc-zh-num">1</span>事件唤醒
        </div>
        <div class="dex-cyc-zh-card">
          用户消息<small>Web UI 或已配对的即时通讯渠道</small>
        </div>
        <div class="dex-cyc-zh-card">
          定时与自唤醒<small>Automations、Monitors、后台进程</small>
        </div>
        <div class="dex-cyc-zh-card">
          协同唤醒<small>防抖合并的 task_wake 或子会话汇报</small>
        </div>
      </div>
      <div class="dex-cyc-zh-arrow">→</div>
      <div class="dex-cyc-zh-step s2">
        <div class="dex-cyc-zh-head">
          <span class="dex-cyc-zh-num">2</span>Session 内执行
        </div>
        <div class="dex-cyc-zh-card">
          恢复对话上下文<small>Main、Child 或 Automation 会话</small>
        </div>
        <div class="dex-cyc-zh-card">
          模型与 Runner<small>PiG Harness 推理 + 绑定 Runner 干活</small>
        </div>
        <div class="dex-cyc-zh-card">
          权限护栏<small>按会话角色裁剪工具、Task ACL、Vault</small>
        </div>
      </div>
      <div class="dex-cyc-zh-arrow">→</div>
      <div class="dex-cyc-zh-step s3">
        <div class="dex-cyc-zh-head">
          <span class="dex-cyc-zh-num">3</span>沉淀状态
        </div>
        <div class="dex-cyc-zh-card">
          长期记忆 (Git)<small>共享 + Bot 私有记忆；24h Dream 整理</small>
        </div>
        <div class="dex-cyc-zh-card">
          Board 任务账本<small>追加 Timeline、推进状态或提审</small>
        </div>
        <div class="dex-cyc-zh-card">
          预约后续工作<small>设定 Monitor、启动后台进程或派子会话</small>
        </div>
      </div>
      <div class="dex-cyc-zh-arrow">→</div>
      <div class="dex-cyc-zh-step s4">
        <div class="dex-cyc-zh-head">
          <span class="dex-cyc-zh-num">4</span>结算（3 种结局）
        </div>
        <div class="dex-cyc-zh-card">
          经 Outbox 发给用户<small>渠道原路回复，或显式调用 notify_user</small>
        </div>
        <div class="dex-cyc-zh-card quiet">
          静默留痕（默认）<small>Web 对话与系统轮次默认不打扰渠道</small>
        </div>
        <div class="dex-cyc-zh-card">
          挂起等人工决策<small>ask_user / 审批 → Board 或渠道确认</small>
        </div>
      </div>
    </div>
    <div class="dex-cyc-zh-loop">
      ↺ 闭环流转：<span>用户的回复、问题答案、到期定时器与任务变更会重新进入第 1 步（Inbox），同时本次 Run 结束回到休眠。</span>
    </div>
    <div class="dex-cyc-zh-prims">
      <div class="dex-cyc-zh-prim">
        <b>1. Event Inbox</b><span>submissions + pi.inbox 去重保序</span>
      </div>
      <div class="dex-cyc-zh-prim">
        <b>2. Timers</b><span>Automations / Monitors / Dreams / 进程</span>
      </div>
      <div class="dex-cyc-zh-prim">
        <b>3. Memory &amp; Board</b><span>Git 记忆库 + 结构化 Task 账本</span>
      </div>
      <div class="dex-cyc-zh-prim">
        <b>4. Permissions</b><span>工具裁剪、Task ACL、ask_user 挂起</span>
      </div>
      <div class="dex-cyc-zh-prim">
        <b>5. Outbox</b><span>默认静默、按 peer 保序可靠投递</span>
      </div>
    </div>
  </section>
</div>
