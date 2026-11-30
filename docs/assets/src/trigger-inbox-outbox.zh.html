<div style="max-width: 1140px; box-sizing: border-box; position: relative;">
  <style>
    .dex-pipe-zh { background: #f8fafc; padding: 24px; color: #1f2937; }
    .dex-pipe-zh-title { margin: 0 0 4px; text-align: center; font-size: 24px; font-weight: 700; }
    .dex-pipe-zh-sub { margin: 0 0 16px; text-align: center; font-size: 13px; color: #676f7e; }
    .dex-pipe-zh-io { display: grid; grid-template-columns: repeat(6, 1fr); gap: 7px; margin-bottom: 14px; }
    .dex-pipe-zh-src { padding: 8px 6px; text-align: center; font-size: 11.5px; font-weight: 600; background: #ffffff; border: 1px dashed #5b6b8c; border-radius: 4px; line-height: 1.3; }
    .dex-pipe-zh-src small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-pipe-zh-row { display: flex; align-items: stretch; gap: 0; }
    .dex-pipe-zh-stage { flex: 1; padding: 12px; border-radius: 6px; background: #eef2fb; border: 1px solid #5b6b8c; display: flex; flex-direction: column; }
    .dex-pipe-zh-stage.s1 { background: #d9e3f4; border-color: #265aac; }
    .dex-pipe-zh-stage.s2 { background: #d4eded; }
    .dex-pipe-zh-stage.s3 { background: #e5defb; }
    .dex-pipe-zh-stage.s4 { background: #daeedd; border-color: #265aac; }
    .dex-pipe-zh-num { display: inline-flex; align-items: center; justify-content: center; width: 20px; height: 20px; border-radius: 50%; background: #2b66c4; color: #ffffff; font-size: 11px; font-weight: 700; margin-right: 6px; }
    .dex-pipe-zh-head { font-size: 12px; font-weight: 700; margin-bottom: 10px; }
    .dex-pipe-zh-item { padding: 7px 8px; margin-bottom: 6px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; font-size: 11.5px; font-weight: 600; line-height: 1.35; }
    .dex-pipe-zh-item:last-child { margin-bottom: 0; }
    .dex-pipe-zh-item small { display: block; font-size: 9.5px; font-weight: 400; color: #676f7e; margin-top: 2px; }
    .dex-pipe-zh-item.exit { border-style: dashed; color: #676f7e; margin-top: auto; }
    .dex-pipe-zh-arrow { display: flex; align-items: center; justify-content: center; width: 28px; flex-shrink: 0; font-size: 18px; font-weight: 700; color: #5b6b8c; }
    .dex-pipe-zh-rules { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; margin-top: 14px; }
    .dex-pipe-zh-rule { padding: 9px 10px; background: #ffffff; border: 1px solid #5b6b8c; border-radius: 4px; text-align: center; }
    .dex-pipe-zh-rule b { display: block; font-size: 12px; color: #265aac; margin-bottom: 2px; }
    .dex-pipe-zh-rule span { font-size: 10px; color: #676f7e; line-height: 1.35; display: block; }
    .dex-pipe-zh-note { margin: 10px 0 0; font-size: 10.5px; color: #676f7e; text-align: center; }
  </style>
  <section class="dex-pipe-zh">
    <h1 class="dex-pipe-zh-title">
      Trigger → Inbox → 执行 → Outbox 全链路流水线
    </h1>
    <p class="dex-pipe-zh-sub">
      6 类触发源全部收敛进统一的 Session Inbox，执行结算后按来源与工具规则精准分流
    </p>
    <div class="dex-pipe-zh-io">
      <div class="dex-pipe-zh-src">Web UI<small>message → 任意会话</small></div>
      <div class="dex-pipe-zh-src">Chat 渠道<small>message → Main</small></div>
      <div class="dex-pipe-zh-src">
        外部事件源<small>Event → Task / 挂起</small>
      </div>
      <div class="dex-pipe-zh-src">
        Scheduler 调度<small>Auto / Monitor / Dream</small>
      </div>
      <div class="dex-pipe-zh-src">后台进程<small>wake → 所属会话</small></div>
      <div class="dex-pipe-zh-src">
        子会话汇报<small>session_result → 父</small>
      </div>
    </div>
    <div class="dex-pipe-zh-row">
      <div class="dex-pipe-zh-stage s1">
        <div class="dex-pipe-zh-head">
          <span class="dex-pipe-zh-num">1</span>入站与路由
        </div>
        <div class="dex-pipe-zh-item">
          渠道 Webhook 缓冲<small>校验配对权限，按 source_key 去重</small>
        </div>
        <div class="dex-pipe-zh-item">
          Event 与 Task 账本<small>匹配任务并合并防抖 task_wake</small>
        </div>
        <div class="dex-pipe-zh-item">
          定时与前置检查<small>扫描到期任务并检查 Runner 在线</small>
        </div>
        <div class="dex-pipe-zh-item exit">
          分支出口：挂起 / 跳过<small>未匹配事件入 event_holds；异常跳过</small>
        </div>
      </div>
      <div class="dex-pipe-zh-arrow">→</div>
      <div class="dex-pipe-zh-stage s2">
        <div class="dex-pipe-zh-head">
          <span class="dex-pipe-zh-num">2</span>Session Inbox
        </div>
        <div class="dex-pipe-zh-item">
          submissions (control.sqlite)<small>持久化意图、origin、producer、回发地址</small>
        </div>
        <div class="dex-pipe-zh-item">
          4 种标准输入类型<small>message · wake · task_wake · session_result</small>
        </div>
        <div class="dex-pipe-zh-item">
          会话级投递闸门<small>严格 FIFO 排队，失败自动重试准入</small>
        </div>
        <div class="dex-pipe-zh-item exit">
          分支出口：撤回 / 已归档<small>未执行前撤回或 Bot 归档，不发回复</small>
        </div>
      </div>
      <div class="dex-pipe-zh-arrow">→</div>
      <div class="dex-pipe-zh-stage s3">
        <div class="dex-pipe-zh-head">
          <span class="dex-pipe-zh-num">3</span>引擎执行
        </div>
        <div class="dex-pipe-zh-item">
          PiG 准入 (pi.inbox)<small>携带稳定 request_id，成功后记 admitted_at</small>
        </div>
        <div class="dex-pipe-zh-item">
          QueueAll 轮次循环<small>模型推理 + 权限裁剪工具 + Runner 执行</small>
        </div>
        <div class="dex-pipe-zh-item">
          Live SSE 实时推送<small>直推 snapshot / item / append 到前端</small>
        </div>
        <div class="dex-pipe-zh-item exit">
          分支出口：Stop / Cancel<small>中止当前轮次；取消会话时清空排队</small>
        </div>
      </div>
      <div class="dex-pipe-zh-arrow">→</div>
      <div class="dex-pipe-zh-stage s4">
        <div class="dex-pipe-zh-head">
          <span class="dex-pipe-zh-num">4</span>结算与出站
        </div>
        <div class="dex-pipe-zh-item">
          渠道回复 Outbox<small>仅当最后一条用户消息来自渠道时自动回发</small>
        </div>
        <div class="dex-pipe-zh-item">
          显式通知 notify_user<small>系统轮次 / wake / 子结果主动触达人的唯一出口</small>
        </div>
        <div class="dex-pipe-zh-item">
          Board 与父会话联动<small>写入 Question、Automation 结果、子汇报</small>
        </div>
        <div class="dex-pipe-zh-item exit">
          静默留痕路径<small>Web 对话与静默 wake 仅保留在 Transcript</small>
        </div>
      </div>
    </div>
    <div class="dex-pipe-zh-rules">
      <div class="dex-pipe-zh-rule">
        <b>自动回发原则</b><span>以最后一条用户输入的来源决定回渠道还是留 Web</span>
      </div>
      <div class="dex-pipe-zh-rule">
        <b>系统轮次零打扰</b><span>wake / task_wake / 子结果默认不自动发渠道</span>
      </div>
      <div class="dex-pipe-zh-rule">
        <b>Outbox 保序投递</b><span>按 peer 严格保序、冻结内容、at-least-once 重试</span>
      </div>
      <div class="dex-pipe-zh-rule">
        <b>单事务原子结算</b><span>收据、Outbox、Question、Run 结果同事务提交</span>
      </div>
    </div>
    <p class="dex-pipe-zh-note">
      底部虚线框表示流程终止出口或静默留痕路径，不触发外部渠道消息。
    </p>
  </section>
</div>
