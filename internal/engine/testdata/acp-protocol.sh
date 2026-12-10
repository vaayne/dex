[ "$*" = acp ]
[ "${DEX_FIXTURE_SECRET-unset}" = unset ]
[ "$PATH" = /usr/bin:/bin ]
ack() { response '"result":{"messageId":"user"}'; }
permission() {
  reply '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{}}'
  IFS= read -r denial
  case "$denial" in
    *'"id":"permission"'*'"outcome":{"outcome":"cancelled"}'*) : > cancelled ;;
    *) exit 1 ;;
  esac
}
session=fixture-session created= resumed=
model=one thinking=low
v1Session() {
  if [ -e v1-legacy ]; then
    printf '"result":{"sessionId":"fixture-session","models":{"currentModelId":"one","availableModels":[{"modelId":"one"},{"modelId":"two","name":"Model Two"}]}}'
    return
  fi
  printf '"result":{"sessionId":"fixture-session","configOptions":[{"id":"model","type":"select","currentValue":"%s","options":[{"value":"one"},{"value":"two"}]},{"id":"thought_level","type":"select","currentValue":"%s","options":[{"value":"low"},{"value":"high"}]}]}' "$model" "$thinking"
}
while IFS= read -r request; do
  request_id=${request#*'"id":'}
  request_id=${request_id%%,*}
  case "$request" in
    *'"method":"initialize"'*)
      reply 'CLI startup notice'
      reply ''
      reply '{"jsonrpc":"1.0"}'
      if [ -e legacy ]; then
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{}}}'
      elif [ -e v1-load ]; then
        case "$request" in *'"clientCapabilities":{}'*'"clientInfo":{"name":"dex","version":"'*) ;; *) exit 1 ;; esac
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}'
      elif [ -e v1 ]; then
        case "$request" in *'"protocolVersion":2'*) ;; *) exit 1 ;; esac
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{}}}}}'
      else
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":2,"capabilities":{"session":{}}}}'
      fi ;;
    *'"method":"session/new"'*)
      [ ! -e saved-session ]
      created=yes
      if [ -e v1 ]; then
        response "$(v1Session)"
        continue
      fi
      reply '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture-session","configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one"},{"value":"two"}]}]}}'
      if [ -e new-busy ]; then
        update '{"sessionUpdate":"state_update","state":"running"}'
      fi ;;
    *'"method":"session/set_config_option"'*'"sessionId":"fixture-session"'*'"type":"id"'*)
      if [ -e v1 ]; then
        case "$request" in
          *'"configId":"model"'*'"value":"two"'*) model=two ;;
          *'"configId":"thought_level"'*'"value":"high"'*) thinking=high ;;
          *) exit 1 ;;
        esac
        response "$(v1Session)"
      else
        response '"error":{"code":-32602,"message":"fixture rejected the selection"}'
      fi ;;
    *'"method":"session/set_model"'*'"modelId":"two"'*'"sessionId":"fixture-session"'*)
      [ -e v1-legacy ] && [ -z "$resumed" ]
      model=two
      response '"result":{}' ;;
    *'"method":"session/load"'*'"sessionId":"fixture-session"'*)
      [ -e v1-load ] && [ -z "$created" ] && [ -e saved-session ] || exit 1
      resumed=yes
      update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"old answer"}}'
      update '{"sessionUpdate":"config_option_update","configOptions":[]}'
      options=$(v1Session)
      update '{"sessionUpdate":"config_option_update","configOptions":'"${options#*'"configOptions":'}"
      reply '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"other-session","update":{"sessionUpdate":"config_option_update","configOptions":[]}}}'
      response '"result":{}' ;;
    *'"method":"session/resume"'*'"sessionId":"fixture-session"'*)
      [ ! -e v1-load ]
      case "$request" in *'"replayFrom"'*) exit 1 ;; esac
      if [ -e v1 ]; then
        [ -z "$created" ] && [ -e saved-session ] || exit 1
        resumed=yes
        if [ -e v1-legacy ]; then
          model=two
          update '{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","type":"select","currentValue":"two","options":[{"value":"two"}]}]}'
        fi
        response "$(v1Session)"
        continue
      fi
      if [ -n "$created" ]; then
        if [ -e new-resume-failure ]; then
          response '"error":{"code":-32002,"message":"fixture rejected resume"}'
          continue
        fi
        if [ -e new-busy ]; then
          update '{"sessionUpdate":"state_update","state":"running"}'
        else
          update '{"sessionUpdate":"state_update","state":"idle"}'
        fi
        if [ -e resume-options ]; then
          response '"result":{"configOptions":[{"configId":"model","type":"select","currentValue":"two","options":[{"value":"one"},{"value":"two"}]}]}'
        elif [ -e resume-no-options ]; then
          response '"result":{}'
        else
          response '"result":{"configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one"},{"value":"two"}]}]}'
        fi
      else
        [ -e saved-session ]
        if [ -e busy ]; then
          update '{"sessionUpdate":"state_update","state":"requires_action"}'
        else
          update '{"sessionUpdate":"state_update","state":"idle"}'
        fi
        response '"result":{"configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one"},{"value":"two"}]}]}'
      fi ;;
    *'"method":"session/prompt"'*)
      : > prompted
      if [ -e v1 ]; then
        case "$request" in *'"sessionId":"fixture-session"'*) ;; *) exit 1 ;; esac
        [ -n "$created$resumed" ] || exit 1
        update '{"sessionUpdate":"tool_call","toolCallId":"inspect","title":"Inspect project","kind":"read","status":"in_progress","rawInput":{"path":"note.txt"}}'
        case "$request" in
          *'"text":"stop-v1"'*)
            update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Waiting for Stop"}}'
            IFS= read -r cancel
            [ "$cancel" = '{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"fixture-session"}}' ] || exit 1
            reply '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"options":[{"kind":"allow_once","optionId":"grant"}]}}'
            IFS= read -r decision
            case "$decision" in *'"id":"permission"'*'"outcome":{"outcome":"cancelled"}'*) ;; *) exit 1 ;; esac
            response '"result":{"stopReason":"cancelled"}'
            : > cancelled
            continue ;;
          *'"text":"rpc-error"'*)
            response '"error":{"code":-32603,"message":"private execution detail"}'
            continue ;;
          *'"text":"disconnect"'*)
            update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Partial reply"}}'
            exit 0 ;;
        esac
        update '{"sessionUpdate":"tool_call_update","toolCallId":"inspect","status":"completed","content":[{"type":"content","content":{"type":"text","text":"Project inspected"}}]}'
        update '{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"Inspecting "}}'
        update '{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"the project"}}'
        update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"fixture "}}'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fixture-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"%s: %s %s"}}}}\n' "${created:+new}${resumed:+resumed}" "$model" "$thinking"
        response '"result":{"stopReason":"end_turn"}'
        continue
      fi
      case "$request" in
        *'"text":"snapshot"'*) update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}' ;;
        *'"text":"rejected"'*)
          response '"error":{"code":-32602,"message":"private rejection detail"}'
          continue ;;
      esac
      case "$request" in *'"text":"late"'*) ;; *'"text":"missing-id"'*) response '"result":{}' ;; *) ack ;; esac
      update '{"sessionUpdate":"state_update","state":"running"}'
      case "$request" in
        *'"text":"tool-content-patch"'*)
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"content","content":{"type":"text","text":"working"}}],"rawOutput":"hidden"}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","rawOutput":null}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","title":"Retitled"}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","status":"completed","content":null}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"content","content":{"type":"text","text":"again"}}]}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[]}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":null,"rawOutput":"exit status 1"}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[],"rawOutput":"exit status 2"}'
          update '{"sessionUpdate":"tool_call_content_chunk","toolCallId":"patch","content":{"type":"content","content":{"type":"text","text":"chunk"}}}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[]}' ;;
        *'"text":"tool-diff"'*)
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"diff","path":"legacy.txt"},{"type":"diff","changes":[{"path":"new.txt","oldPath":"old.txt"},{"path":"other.txt"}]}]}' ;;
        *'"text":"tool-join"'*)
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"content","content":{"type":"text","text":"/tmp/pro"}}]}'
          update '{"sessionUpdate":"tool_call_content_chunk","toolCallId":"patch","content":{"type":"content","content":{"type":"text","text":"ject"}}}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"content","content":{"type":"text","text":"/tmp/pro"}},{"type":"content","content":{"type":"text","text":"ject"}},{"type":"terminal","terminalId":"build"},{"type":"content","content":{"type":"text","text":"done"}}]}' ;;
        *'"text":"tool-terminal"'*)
          update '{"sessionUpdate":"tool_call","toolCallId":"cmd","title":"Run","kind":"execute","content":[{"type":"terminal","terminalId":"cmd"}]}'
          update '{"sessionUpdate":"terminal_update","terminalId":"cmd","output":{"data":"bGluZTENCg=="}}'
          update '{"sessionUpdate":"terminal_output_chunk","terminalId":"cmd","data":"bGluZTINCg=="}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"cmd","status":"completed"}' ;;
        *'"text":"permission"'*)
          permission ;;
        *'"text":"allow-once"'*|*'"text":"no-allow-once"'*)
          options='{"kind":"allow_always","optionId":"permanent"},{"kind":"reject_once","optionId":"decline"}'
          case "$request" in
            *'"text":"allow-once"'*) options="$options"',{"kind":"allow_once","optionId":"first-grant"},{"kind":"allow_once","optionId":"second-grant"}' ;;
          esac
          reply '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"sessionId":"fixture-session","options":['"$options"']}}'
          IFS= read -r decision
          case "$decision" in
            *'"id":"permission"'*'"outcome":{"optionId":"'*'","outcome":"selected"}'*)
              decision=${decision#*'"optionId":"'}
              : > "${decision%%'"'*}" ;;
            *) exit 1 ;;
          esac ;;
        *'"text":"blocked-stdin"'*)
          printf '%s' '{"jsonrpc":"2.0","method":"session/request_permission","id":"'
          /usr/bin/head -c 1048576 /dev/zero | /usr/bin/tr '\000' x
          reply '","params":{"sessionId":"fixture-session","options":[{"kind":"allow_once","optionId":"grant"}]}}'
          # The permission response is larger than the input pipe.
          kill -STOP "$$" ;;
        *'"text":"large"'*)
          printf '%s' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fixture-session","update":{"sessionUpdate":"tool_call_update","diff":"'
          /usr/bin/head -c 1700000 /dev/zero | /usr/bin/tr '\000' x
          reply '"}}}'
          reply 'CLI progress notice' ;;
      esac
      case "$request" in
        *'"text":"upsert"'*)
          update '{"sessionUpdate":"agent_message","messageId":"answer","content":[{"type":"text","text":"fixture"}]}'
          update '{"sessionUpdate":"agent_thought","messageId":"answer","content":[{"type":"text","text":"Thinking"}]}'
          update '{"sessionUpdate":"agent_message","messageId":"answer","content":[{"type":"text","text":"fixture"}]}'
          update '{"sessionUpdate":"agent_message","messageId":"answer","content":[{"type":"text","text":"fixture answer"}]}' ;;
        *) update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"fixture answer"}}' ;;
      esac
      case "$request" in
        *'"text":"no-end"'*)
          reply '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"other-session","update":{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}}}' ;;
        *'"text":"unknown-then-idle"'*)
          update '{"sessionUpdate":"state_update","state":"unknown"}'
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}'
          exit 0 ;;
        *'"text":"max-tokens"'*) update '{"sessionUpdate":"state_update","state":"idle","stopReason":"max_tokens"}' ;;
        *'"text":"null-stop"'*) update '{"sessionUpdate":"state_update","state":"idle","stopReason":null}' ;;
        *) update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}' ;;
      esac
      case "$request" in
        *'"text":"late"'*) ack ;;
      esac ;;
    *) exit 1 ;;
  esac
done
: > saved-session
