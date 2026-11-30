<div style="max-width: 1140px; box-sizing: border-box; position: relative;">
  <style>
    .dex-arch-zh { background: #f8fafc; padding: 24px; color: #1f2937; }
    .dex-arch-zh-title { margin: 0 0 4px; text-align: center; font-size: 24px; font-weight: 700; }
    .dex-arch-zh-sub { margin: 0 0 18px; text-align: center; font-size: 13px; color: #676f7e; }
    .dex-arch-zh-body { display: grid; grid-template-columns: 205px 1fr 205px; gap: 12px; align-items: stretch; }
    .dex-arch-zh-wing { display: flex; flex-direction: column; padding: 12px; border-radius: 6px; background: #dfe5fb; border: 2px solid #334155; }
    .dex-arch-zh-wing-head { font-size: 12px; font-weight: 700; letter-spacing: 0.06em; text-align: center; padding-bottom: 8px; margin-bottom: 10px; border-bottom: 1px solid #5b6b8c; }
    .dex-arch-zh-wing-items { display: grid; gap: 8px; flex: 1; align-content: start; }
    .dex-arch-zh-wing-item { padding: 8px 9px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 12px; font-weight: 600; line-height: 1.35; text-align: center; }
    .dex-arch-zh-wing-item small { display: block; font-size: 10px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-arch-zh-wing-foot { margin-top: 10px; padding-top: 8px; border-top: 1px solid #5b6b8c; font-size: 10px; color: #676f7e; text-align: center; line-height: 1.4; }
    .dex-arch-zh-core { display: grid; gap: 8px; align-content: stretch; }
    .dex-arch-zh-layer { padding: 10px 12px; border-radius: 5px; border: 1px solid #5b6b8c; }
    .dex-arch-zh-layer.entry { background: #d9e3f4; }
    .dex-arch-zh-layer.ctrl { background: #d4eded; }
    .dex-arch-zh-layer.exec { background: #e5defb; }
    .dex-arch-zh-layer.data { background: #daeedd; }
    .dex-arch-zh-layer.run { background: #e7e1dc; }
    .dex-arch-zh-head { display: flex; align-items: baseline; gap: 8px; margin-bottom: 8px; }
    .dex-arch-zh-name { font-size: 12px; font-weight: 700; }
    .dex-arch-zh-note { font-size: 10.5px; color: #676f7e; }
    .dex-arch-zh-grid { display: grid; gap: 6px; }
    .dex-arch-zh-grid.c3 { grid-template-columns: repeat(3, 1fr); }
    .dex-arch-zh-grid.c4 { grid-template-columns: repeat(4, 1fr); }
    .dex-arch-zh-box { padding: 7px 8px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11.5px; font-weight: 600; line-height: 1.35; text-align: center; }
    .dex-arch-zh-box small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-arch-zh-box.hi { border: 2px solid #265aac; }
    .dex-arch-zh-foot { margin-top: 12px; display: flex; align-items: center; gap: 10px; justify-content: center; font-size: 11px; color: #676f7e; }
    .dex-arch-zh-foot i { display: block; flex: 0 0 70px; height: 0; border-top: 2px solid #334155; }
  </style>
  <section class="dex-arch-zh">
    <h1 class="dex-arch-zh-title">Dex 系统分层架构全景</h1>
    <p class="dex-arch-zh-sub">
      单 Go 进程 (cmd/dex) · 五层清晰解耦 · 双 SQLite 数据分治 · 左右两翼横切能力
    </p>
    <div class="dex-arch-zh-body">
      <aside class="dex-arch-zh-wing">
        <div class="dex-arch-zh-wing-head">投递与实时流</div>
        <div class="dex-arch-zh-wing-items">
          <div class="dex-arch-zh-wing-item">
            Live SSE 实时流<small>直连引擎投影 (snapshot / item / append / run)</small>
          </div>
          <div class="dex-arch-zh-wing-item">
            Channel Outbox 投递<small>按 peer 严格保序、失败指数退避重试</small>
          </div>
          <div class="dex-arch-zh-wing-item">
            Webhook 入站缓冲<small>渠道回调异步落盘与去重</small>
          </div>
          <div class="dex-arch-zh-wing-item">
            Web 显式通知<small>notify_user 写入 web_notifications</small>
          </div>
        </div>
        <div class="dex-arch-zh-wing-foot">
          与模型执行解耦，慢客户端或网络抖动绝不阻塞运行。
        </div>
      </aside>
      <div class="dex-arch-zh-core">
        <div class="dex-arch-zh-layer entry">
          <div class="dex-arch-zh-head">
            <span class="dex-arch-zh-name">1. 触发与入口层</span><span class="dex-arch-zh-note">所有外部与内部事件最终收敛为 Session 持久化输入</span>
          </div>
          <div class="dex-arch-zh-grid c4">
            <div class="dex-arch-zh-box">
              Web / Native 客户端<small>HTTP API 与本地桥接</small>
            </div>
            <div class="dex-arch-zh-box">
              即时通讯渠道<small>Telegram / 飞书 / 微信</small>
            </div>
            <div class="dex-arch-zh-box">
              外部事件源 (Sources)<small>GitHub / Webhook / Email</small>
            </div>
            <div class="dex-arch-zh-box">
              调度器与内部唤醒<small>Automations / Monitors / Dreams</small>
            </div>
          </div>
        </div>
        <div class="dex-arch-zh-layer ctrl">
          <div class="dex-arch-zh-head">
            <span class="dex-arch-zh-name">2. 控制面业务层 (Control Plane)</span><span class="dex-arch-zh-note">负责配置、鉴权、路由与结算事务</span>
          </div>
          <div class="dex-arch-zh-grid c4">
            <div class="dex-arch-zh-box">
              Bot 与全局配置<small>模型、指令、渠道绑定</small>
            </div>
            <div class="dex-arch-zh-box hi">
              Session 与 Inbox<small>submissions 收据、准入、结算</small>
            </div>
            <div class="dex-arch-zh-box">
              Board 与 Task 账本<small>任务状态、event_holds、防抖唤醒</small>
            </div>
            <div class="dex-arch-zh-box">
              Automation 与提问<small>定时结果、ask_user 阻塞决策</small>
            </div>
          </div>
        </div>
        <div class="dex-arch-zh-layer exec">
          <div class="dex-arch-zh-head">
            <span class="dex-arch-zh-name">3. 执行引擎层 (internal/engine)</span><span class="dex-arch-zh-note">每个打开的 Bot 独立一个 PiG Harness</span>
          </div>
          <div class="dex-arch-zh-grid c3">
            <div class="dex-arch-zh-box hi">
              PiG Harness 与 pi.inbox<small>QueueAll 轮次执行、Transcript、重试</small>
            </div>
            <div class="dex-arch-zh-box">
              模型目录与本地 ACP<small>内置/自定义 Provider、自动回退、ACP CLI</small>
            </div>
            <div class="dex-arch-zh-box">
              工具、Skills 与 MCP<small>按 Main / Child / Automation 裁剪权限</small>
            </div>
          </div>
        </div>
        <div class="dex-arch-zh-layer data">
          <div class="dex-arch-zh-head">
            <span class="dex-arch-zh-name">4. 存储与记忆层</span><span class="dex-arch-zh-note">双 SQLite 严格分治 + 全局 Git 记忆仓库</span>
          </div>
          <div class="dex-arch-zh-grid c3">
            <div class="dex-arch-zh-box hi">
              control.sqlite (业务库)<small>Bot / Session / submissions / Board / Outbox</small>
            </div>
            <div class="dex-arch-zh-box hi">
              agents/&lt;id&gt;/state.sqlite<small>仅引擎可读写：pi.inbox / Runs / Transcript</small>
            </div>
            <div class="dex-arch-zh-box">
              memory/ Git 记忆库<small>全局共享 MEMORY.md + 各 Bot 独立记忆</small>
            </div>
          </div>
        </div>
        <div class="dex-arch-zh-layer run">
          <div class="dex-arch-zh-head">
            <span class="dex-arch-zh-name">5. Runner 执行宿主层</span><span class="dex-arch-zh-note">Session 级绑定命令与文件执行环境，绝不静默降级</span>
          </div>
          <div class="dex-arch-zh-grid c4">
            <div class="dex-arch-zh-box">
              Local Runner<small>本机执行，POSIX 进程组管控</small>
            </div>
            <div class="dex-arch-zh-box">
              SSH Machine<small>共享 SSH 连接、探测登录 PATH</small>
            </div>
            <div class="dex-arch-zh-box">
              Outbound Machine<small>dex-agent 反向 WebSocket RPC</small>
            </div>
            <div class="dex-arch-zh-box">
              E2B Sandbox<small>云端或本地 Docker/VM 沙箱</small>
            </div>
          </div>
        </div>
      </div>
      <aside class="dex-arch-zh-wing">
        <div class="dex-arch-zh-wing-head">可靠性与安全边界</div>
        <div class="dex-arch-zh-wing-items">
          <div class="dex-arch-zh-wing-item">
            双库隔离原则<small>业务层绝不直接打开 state.sqlite</small>
          </div>
          <div class="dex-arch-zh-wing-item">
            全局幂等 request_id<small>崩溃重启自动对齐，不丢不重</small>
          </div>
          <div class="dex-arch-zh-wing-item">
            控制面密钥与记忆<small>Vault 解密、MCP、Memory 留在主机</small>
          </div>
          <div class="dex-arch-zh-wing-item">
            维护租约与归档闸门<small>升级/归档前安全静默准入</small>
          </div>
        </div>
        <div class="dex-arch-zh-wing-foot">
          在事务与准入边界强制执行，贯穿全部五层。
        </div>
      </aside>
    </div>
    <div class="dex-arch-zh-foot">
      <i></i><span>左右两翼横跨整个进程生命周期；蓝色粗框为核心持久化主链路</span><i></i>
    </div>
  </section>
</div>
