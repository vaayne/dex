<div style="max-width: 1120px; box-sizing: border-box; position: relative;">
  <style>
    .dex-bnd-zh { background: #f8fafc; padding: 24px; color: #1f2937; }
    .dex-bnd-zh-title { margin: 0 0 4px; text-align: center; font-size: 24px; font-weight: 700; }
    .dex-bnd-zh-sub { margin: 0 0 18px; text-align: center; font-size: 13px; color: #676f7e; }
    .dex-bnd-zh-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; margin-bottom: 14px; }
    .dex-bnd-zh-panel { padding: 14px; border-radius: 6px; border: 2px solid #5b6b8c; display: flex; flex-direction: column; gap: 10px; }
    .dex-bnd-zh-panel.ctrl { background: #d4eded; border-color: #265aac; }
    .dex-bnd-zh-panel.exec { background: #e5defb; border-color: #5b6b8c; }
    .dex-bnd-zh-phead { display: flex; align-items: baseline; justify-content: space-between; gap: 8px; }
    .dex-bnd-zh-pname { font-size: 13.5px; font-weight: 700; }
    .dex-bnd-zh-ptag { font-size: 10px; font-weight: 700; padding: 2px 8px; border-radius: 10px; background: #ffffff; border: 1px solid #5b6b8c; color: #265aac; }
    .dex-bnd-zh-items { display: grid; grid-template-columns: repeat(2, 1fr); gap: 8px; }
    .dex-bnd-zh-box { padding: 9px 10px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11.5px; font-weight: 600; line-height: 1.35; }
    .dex-bnd-zh-box small { display: block; font-size: 10px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-bnd-zh-db { padding: 10px 12px; background: #daeedd; border: 2px solid #265aac; border-radius: 5px; font-size: 12px; font-weight: 700; text-align: center; margin-top: auto; }
    .dex-bnd-zh-db small { display: block; font-size: 10px; font-weight: 400; color: #1f2937; margin-top: 2px; }
    .dex-bnd-zh-bridge { padding: 8px 14px; margin-bottom: 14px; border-radius: 5px; background: #dfe5fb; border: 1px solid #265aac; text-align: center; font-size: 11.5px; font-weight: 600; }
    .dex-bnd-zh-bridge span { font-weight: 400; color: #676f7e; }
    .dex-bnd-zh-bottom { display: grid; grid-template-columns: 1fr 1.35fr; gap: 14px; }
    .dex-bnd-zh-strip { padding: 12px 14px; border-radius: 6px; border: 1px solid #5b6b8c; }
    .dex-bnd-zh-strip.deliv { background: #d9e3f4; }
    .dex-bnd-zh-strip.run { background: #e7e1dc; }
    .dex-bnd-zh-shead { font-size: 11.5px; font-weight: 700; margin-bottom: 8px; }
    .dex-bnd-zh-sgrid { display: grid; gap: 7px; }
    .dex-bnd-zh-sgrid.c2 { grid-template-columns: repeat(2, 1fr); }
    .dex-bnd-zh-sgrid.c4 { grid-template-columns: repeat(4, 1fr); }
    .dex-bnd-zh-chip { padding: 7px 8px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11px; font-weight: 600; text-align: center; line-height: 1.3; }
    .dex-bnd-zh-chip small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
  </style>
  <section class="dex-bnd-zh">
    <h1 class="dex-bnd-zh-title">Dex 核心架构：三条不可妥协的硬边界</h1>
    <p class="dex-bnd-zh-sub">
      单 Go 进程 (cmd/dex) 内部按“双库数据归属 · 投递解耦 · 执行宿主隔离”清晰切分
    </p>
    <div class="dex-bnd-zh-grid">
      <div class="dex-bnd-zh-panel ctrl">
        <div class="dex-bnd-zh-phead">
          <span class="dex-bnd-zh-pname">控制面 (Control Plane · 业务层)</span><span class="dex-bnd-zh-ptag">边界 1A</span>
        </div>
        <div class="dex-bnd-zh-items">
          <div class="dex-bnd-zh-box">
            Bot 与配置<small>模型、指令、渠道绑定、Vault</small>
          </div>
          <div class="dex-bnd-zh-box">
            Session 与 Inbox<small>submissions 收据、准入闸门、结算</small>
          </div>
          <div class="dex-bnd-zh-box">
            Board 与任务账本<small>Tasks、event_holds、防抖唤醒</small>
          </div>
          <div class="dex-bnd-zh-box">
            调度器与人工决策<small>Automations、Monitors、ask_user</small>
          </div>
        </div>
        <div class="dex-bnd-zh-db">
          control.sqlite<small>全部业务事实、收据、Board 状态与 Outbox 队列的唯一数据源</small>
        </div>
      </div>
      <div class="dex-bnd-zh-panel exec">
        <div class="dex-bnd-zh-phead">
          <span class="dex-bnd-zh-pname">执行面 (Execution Plane · internal/engine)</span><span class="dex-bnd-zh-ptag">边界 1B</span>
        </div>
        <div class="dex-bnd-zh-items">
          <div class="dex-bnd-zh-box">
            PiG Harness (每 Bot 一个)<small>QueueAll 轮次、重试、Transcript</small>
          </div>
          <div class="dex-bnd-zh-box">
            模型目录与本地 ACP<small>内置/自定义、自动回退、ACP CLI</small>
          </div>
          <div class="dex-bnd-zh-box">
            工具、Skills 与 MCP<small>按 Main / Child / Automation 裁剪</small>
          </div>
          <div class="dex-bnd-zh-box">
            memory/ Git 仓库<small>共享 MEMORY.md + Bot 私有目录</small>
          </div>
        </div>
        <div class="dex-bnd-zh-db">
          agents/&lt;id&gt;/state.sqlite<small>仅引擎可打开：pi.inbox、Runs、Transcript、工具调用（业务层绝不直读）</small>
        </div>
      </div>
    </div>
    <div class="dex-bnd-zh-bridge">
      边界 1 契约：<span>控制面仅通过强类型 Go 接口 + 稳定 request_id 调用引擎，双库不共享事务，崩溃后按 request_id 自动对齐。</span>
    </div>
    <div class="dex-bnd-zh-bottom">
      <div class="dex-bnd-zh-strip deliv">
        <div class="dex-bnd-zh-shead">边界 2 · 投递与执行解耦</div>
        <div class="dex-bnd-zh-sgrid c2">
          <div class="dex-bnd-zh-chip">
            Live SSE 实时流<small>直连引擎投影 → 浏览器</small>
          </div>
          <div class="dex-bnd-zh-chip">
            Outbox 渠道投递<small>按 peer 保序退避重试</small>
          </div>
        </div>
      </div>
      <div class="dex-bnd-zh-strip run">
        <div class="dex-bnd-zh-shead">
          边界 3 · Session 级 Runner 隔离（Vault / Memory / MCP 留在控制主机）
        </div>
        <div class="dex-bnd-zh-sgrid c4">
          <div class="dex-bnd-zh-chip">Local<small>本机 Setsid</small></div>
          <div class="dex-bnd-zh-chip">SSH<small>共享隧道</small></div>
          <div class="dex-bnd-zh-chip">dex-agent<small>反向 WS</small></div>
          <div class="dex-bnd-zh-chip">E2B<small>云/本地沙箱</small></div>
        </div>
      </div>
    </div>
  </section>
</div>
