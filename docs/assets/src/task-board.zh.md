<div style="max-width: 1140px; box-sizing: border-box; position: relative;">
  <style>
    .dex-board-zh { background: #f8fafc; padding: 24px; color: #1f2937; }
    .dex-board-zh-title { margin: 0 0 4px; text-align: center; font-size: 24px; font-weight: 700; }
    .dex-board-zh-sub { margin: 0 0 16px; text-align: center; font-size: 13px; color: #676f7e; }
    .dex-board-zh-global { padding: 12px 14px; border-radius: 6px; background: #dfe5fb; border: 2px solid #265aac; margin-bottom: 12px; }
    .dex-board-zh-ghead { display: flex; align-items: baseline; gap: 8px; margin-bottom: 9px; }
    .dex-board-zh-gname { font-size: 12px; font-weight: 700; }
    .dex-board-zh-gnote { font-size: 10.5px; color: #676f7e; }
    .dex-board-zh-ggrid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; }
    .dex-board-zh-card { padding: 8px 9px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11.5px; font-weight: 600; line-height: 1.35; text-align: center; }
    .dex-board-zh-card small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-board-zh-bots { display: grid; grid-template-columns: 1.35fr 1fr; gap: 12px; margin-bottom: 12px; }
    .dex-board-zh-bot { padding: 12px; border-radius: 6px; background: #eef2fb; border: 1px solid #5b6b8c; }
    .dex-board-zh-bhead { display: flex; align-items: center; gap: 8px; margin-bottom: 10px; }
    .dex-board-zh-bname { font-size: 12.5px; font-weight: 700; }
    .dex-board-zh-bmeta { font-size: 10.5px; color: #676f7e; }
    .dex-board-zh-badge { margin-left: auto; font-size: 10px; font-weight: 700; padding: 2px 8px; border-radius: 10px; background: #daeedd; color: #1f7a33; }
    .dex-board-zh-badge.rev { background: #fdeedc; color: #8a5a00; }
    .dex-board-zh-zones { display: grid; gap: 8px; }
    .dex-board-zh-zones.c3 { grid-template-columns: repeat(3, 1fr); }
    .dex-board-zh-zones.c2 { grid-template-columns: repeat(2, 1fr); }
    .dex-board-zh-zone { padding: 9px; border-radius: 4px; background: #ffffff; border: 1px dashed #5b6b8c; }
    .dex-board-zh-zhead { font-size: 10.5px; font-weight: 700; color: #676f7e; margin-bottom: 7px; text-align: center; }
    .dex-board-zh-stack { display: grid; gap: 5px; }
    .dex-board-zh-node { padding: 6px 7px; font-size: 11px; font-weight: 600; line-height: 1.3; background: #eef2fb; border: 1px solid #5b6b8c; border-radius: 3px; text-align: center; }
    .dex-board-zh-node.pri { background: #d9e3f4; border-color: #265aac; }
    .dex-board-zh-node small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-board-zh-rules { padding: 11px 14px; border-radius: 6px; background: #ffffff; border: 1px dashed #5b6b8c; }
    .dex-board-zh-rhead { font-size: 11px; font-weight: 700; color: #676f7e; margin-bottom: 8px; }
    .dex-board-zh-rgrid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; }
    .dex-board-zh-chip { padding: 7px 8px; font-size: 10.5px; line-height: 1.35; text-align: center; background: #f8fafc; border: 1px solid #5b6b8c; border-radius: 3px; }
    .dex-board-zh-chip b { display: block; font-size: 11px; color: #1f2937; margin-bottom: 2px; }
    .dex-board-zh-note { margin: 10px 0 0; font-size: 10.5px; color: #676f7e; text-align: center; }
  </style>
  <section class="dex-board-zh">
    <h1 class="dex-board-zh-title">多 Bot 委派与 Board 全局协同架构</h1>
    <p class="dex-board-zh-sub">
      Board 是跨 Bot 共享的工作账本，Session 负责实际执行，两者通过防抖合并的 task_wake 连接
    </p>
    <div class="dex-board-zh-global">
      <div class="dex-board-zh-ghead">
        <span class="dex-board-zh-gname">全局 Board (/board) — 跨所有活跃 Bot 共享</span><span class="dex-board-zh-gnote">统一承载任务账本、人工注意力与跨 Bot 协同</span>
      </div>
      <div class="dex-board-zh-ggrid">
        <div class="dex-board-zh-card">
          Task 任务账本 (T-N)<small>tasks + 追加式 task_entries + 子任务依赖</small>
        </div>
        <div class="dex-board-zh-card">
          Needs you (待你处理)<small>活跃 Question、人工审阅、缺模型提醒</small>
        </div>
        <div class="dex-board-zh-card">
          Held Events (挂起事件)<small>未匹配或跨任务的外部事件 (event_holds)</small>
        </div>
        <div class="dex-board-zh-card">
          Updates (自动化结果)<small>未处理的失败或非重复变更 Automation</small>
        </div>
      </div>
    </div>
    <div class="dex-board-zh-bots">
      <div class="dex-board-zh-bot">
        <div class="dex-board-zh-bhead">
          <span class="dex-board-zh-bname">Bot A</span><span class="dex-board-zh-bmeta">独立 state.sqlite 与默认 Runner</span><span class="dex-board-zh-badge">负责人 (Assignee)</span>
        </div>
        <div class="dex-board-zh-zones c3">
          <div class="dex-board-zh-zone">
            <div class="dex-board-zh-zhead">Main (前台接待)</div>
            <div class="dex-board-zh-stack">
              <div class="dex-board-zh-node pri">
                Web + 渠道共享<small>短回复、分诊与派活</small>
              </div>
              <div class="dex-board-zh-node">
                task_update / split<small>接收防抖合并的 task_wake</small>
              </div>
              <div class="dex-board-zh-node">
                ask_user 提问<small>每会话最多 1 个活跃问题</small>
              </div>
            </div>
          </div>
          <div class="dex-board-zh-zone">
            <div class="dex-board-zh-zhead">Child (子会话)</div>
            <div class="dex-board-zh-stack">
              <div class="dex-board-zh-node pri">
                并行干活工人<small>session_new / session_fork</small>
              </div>
              <div class="dex-board-zh-node">
                session_report<small>以 session_result 回传父会话</small>
              </div>
              <div class="dex-board-zh-node">
                权限裁剪<small>不能再建子会话或 ask_user</small>
              </div>
            </div>
          </div>
          <div class="dex-board-zh-zone">
            <div class="dex-board-zh-zhead">后台自主运行</div>
            <div class="dex-board-zh-stack">
              <div class="dex-board-zh-node">
                Automations<small>automation_report → Updates</small>
              </div>
              <div class="dex-board-zh-node">
                Monitors / Process<small>以 wake 唤醒所属原会话</small>
              </div>
              <div class="dex-board-zh-node">
                Dream (隐藏)<small>每 24h 自动整理共享记忆</small>
              </div>
            </div>
          </div>
        </div>
      </div>
      <div class="dex-board-zh-bot">
        <div class="dex-board-zh-bhead">
          <span class="dex-board-zh-bname">Bot B</span><span class="dex-board-zh-bmeta">独立模型、Skills 与私有记忆</span><span class="dex-board-zh-badge rev">协作者 / Reviewer</span>
        </div>
        <div class="dex-board-zh-zones c2">
          <div class="dex-board-zh-zone">
            <div class="dex-board-zh-zhead">Main (审阅者)</div>
            <div class="dex-board-zh-stack">
              <div class="dex-board-zh-node pri">
                task_review<small>收到提审 task_wake 后审阅</small>
              </div>
              <div class="dex-board-zh-node">
                通过 / 打回修改<small>打回时自动唤醒 Bot A Main</small>
              </div>
            </div>
          </div>
          <div class="dex-board-zh-zone">
            <div class="dex-board-zh-zhead">跨 Bot 子会话</div>
            <div class="dex-board-zh-stack">
              <div class="dex-board-zh-node pri">
                由 Bot A 派生<small>使用 Bot B 的模型与技能运行</small>
              </div>
              <div class="dex-board-zh-node">
                session_result<small>结果直传回 Bot A 的 Main</small>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
    <div class="dex-board-zh-rules">
      <div class="dex-board-zh-rhead">协同与权限核心不变量</div>
      <div class="dex-board-zh-rgrid">
        <div class="dex-board-zh-chip">
          <b>task_wake 防抖合并</b>每个 Main 最多 1 条待准入唤醒，仅带任务指针（按需 task_read）
        </div>
        <div class="dex-board-zh-chip">
          <b>Task ≠ Session</b>Task 仅关联各 Bot 会话，不接管执行，转派只改变后续唤醒目标
        </div>
        <div class="dex-board-zh-chip">
          <b>子会话最小权限</b>关联 Child 仅能读写该 Task，且不会顺带给其所属 Bot 的 Main 授权
        </div>
        <div class="dex-board-zh-chip">
          <b>外部输入信任边界</b>外部事件正文仅保留在人工 Timeline，模型侧不凭外部文本提权
        </div>
      </div>
    </div>
    <p class="dex-board-zh-note">
      实线框表示 Bot 与 Board 的数据归属边界，虚线框表示 Bot 内部不同角色的 Session 执行域。
    </p>
  </section>
</div>
