[ "$*" = acp ]
check_mcp_servers() {
  case "$1" in
    *'"mcpServers":[]'*|*'"mcpServers":[{'*'"type":"stdio"'*) ;;
    *) printf '%s\n' '{"jsonrpc":"2.0","id":'"$2"',"error":{"code":-32602,"message":"MCP server requires type: stdio"}}'; return 1 ;;
  esac
}
options='[{"configId":"model","type":"select","currentValue":"default","options":[{"value":"default","name":"CLI default"},{"value":"model-a","name":"Model A"},{"value":"model-b","name":"Model B"}]},{"configId":"fast","category":"speed","type":"boolean","currentValue":false},{"configId":"reasoning","category":"thought_level","type":"select","currentValue":"low","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]}]'
model=default thinking=low phase=loaded next=2
while IFS= read -r request; do
  request_id=${request#*'"id":'}
  request_id=${request_id%%,*}
  case "$request" in
    *'"method":"initialize"'*)
      case "$request" in *'"capabilities":'*'"info":{"name":"dex","version":"'*'"protocolVersion":2'*) ;; *) exit 1 ;; esac
      reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":2,"capabilities":{"session":{"systemPrompt":{},"mcp":{"stdio":{}}}}}}' ;;
    *'"method":"session/new"'*)
      cwd=${request#*'"cwd":"'}
      cd "${cwd%%'"'*}"
      if [ -f acp-capture-mcp ]; then printf '%s\n' "$request" > acp-mcp-new; fi
      check_mcp_servers "$request" "$next" || continue
      printf '%s\n' new >> acp-creation
      if [ -f acp-login-required ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"private login detail"}}\n' "$request_id"
        continue
      fi
      session=fixture-$$
      printf '%s\n' "$session" > acp-session
      : > "$session.acp"
      phase=new
      next=$((request_id + 1))
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"%s","configOptions":%s}}\n' "$request_id" "$session" "$options"
      update '{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"compact","description":"Compact the context"}]}' ;;
    *'"method":"session/resume"'*)
      case "$request" in *'"replayFrom"'*) exit 1 ;; esac
      if [ -f acp-capture-mcp ]; then printf '%s\n' "$request" > acp-mcp-resume; fi
      check_mcp_servers "$request" "$next" || continue
      session=${request#*'"sessionId":"'}
      session=${session%%'"'*}
      [ -f "$session.acp" ]
      if [ -f acp-default-only ]; then
        options='[{"configId":"model","type":"select","currentValue":"default","options":[{"value":"default","name":"Default"}]}]'
      fi
      if [ -f acp-no-options ]; then options='[]'; fi
      state=idle
      if [ "$phase" = loaded ]; then
        if [ -f acp-forgot-session ]; then
          printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32002,"message":"private session detail"}}\n' "$request_id"
          continue
        fi
        if [ -f acp-resume-login ]; then
          printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"private login detail"}}\n' "$request_id"
          continue
        fi
        if [ -f acp-resume-exit ]; then exit 0; fi
        if [ -f acp-resume-busy ]; then state=running; fi
      fi
      update '{"sessionUpdate":"state_update","state":"'"$state"'","background":[]}'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":%s}}\n' "$request_id" "$options"
      update '{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"compact","description":"Compact the context"}]}'
      next=$((request_id + 1)) ;;
    *'"method":"session/set_config_option"'*'"sessionId":"'"$session"'"'*)
      case "$request" in *'"id":'"$next"','*'"type":"id"'*) ;; *) exit 1 ;; esac
      case "$request" in
        *'"configId":"model"'*'"value":"model-a"'*) model=model-a ;;
        *'"configId":"model"'*'"value":"model-b"'*) model=model-b ;;
        *'"configId":"reasoning"'*'"value":"high"'*) thinking=high ;;
        *) exit 1 ;;
      esac
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$next"
      next=$((next + 1)) ;;
    *'"method":"session/prompt"'*'"sessionId":"'"$session"'"'*)
      case "$request" in *'"id":'"$next"','*) ;; *) exit 1 ;; esac
      text=${request#*'"text":"'}
      text=${text%'","type":"text"}],'*}
      printf '%s\n' "$text" >> acp-prompts
      printf '%s %s\n' "$session" "$text" >> acp-prompt-sessions
      if [ -f acp-reject-prompt ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Not inserted"}}\n' "$next"
        continue
      fi
      if [ "$text" = hold-reject ]; then
        printf '%s\n' "$$" > hold-reject.pid
        IFS= read -r cancel
        case "$cancel" in *'"method":"session/cancel"'*) ;; *) exit 1 ;; esac
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32800,"message":"Not inserted"}}\n' "$next"
        continue
      fi
      printf '{"jsonrpc":"2.0","id":%s,"result":{"messageId":"user"}}\n' "$next"
      update '{"sessionUpdate":"state_update","state":"running","background":[]}'
      if [ -f acp-capture-mcp ] && [ -p acp-release ]; then read -r release < acp-release; fi
      case "$text" in
        stream)
          update '{"sessionUpdate":"agent_thought_chunk","messageId":"answer","content":{"type":"text","text":"Inspecting the project"}}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"inspect","name":"Inspect project","kind":"read","status":"in_progress","rawInput":{"path":"note.txt"}}'
          update '{"sessionUpdate":"tool_call_content_chunk","toolCallId":"inspect","content":{"type":"content","content":{"type":"text","text":"Inspecting"}}}'
          update '{"sessionUpdate":"tool_call_content_chunk","toolCallId":"inspect","content":{"type":"content","content":{"type":"text","text":". Still working"}}}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"temporary","title":"Temporary output","status":"in_progress","content":[{"type":"content","content":{"type":"text","text":"temporary"}}]}'
          update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"Found "}}'
          read -r release < acp-release
          update '{"sessionUpdate":"tool_call_update","toolCallId":"inspect","status":"completed","content":[{"type":"content","content":{"type":"text","text":"Project inspected"}}]}'
          update '{"sessionUpdate":"agent_message","messageId":"answer","content":[{"type":"text","text":"Found a note."}]}'
          read -r release < acp-release
          update '{"sessionUpdate":"tool_call_update","toolCallId":"temporary","name":"temporary_tool","status":"completed","content":[]}'
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}'
          continue ;;
        tool-only)
          update '{"sessionUpdate":"tool_call_update","toolCallId":"inspect","name":"Inspect project","kind":"read","status":"completed","rawInput":{"path":"private-input.txt"},"rawOutput":"private tool output"}'
          update '{"sessionUpdate":"agent_thought_chunk","messageId":"answer","content":{"type":"text","text":"private reasoning"}}'
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}'
          continue ;;
        disconnect)
          exit 0 ;;
        idle-heartbeats)
          for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
            /bin/sleep 0.3
            reply 'CLI progress notice'
          done
          printf '%s\n' "$$" > idle-heartbeats.pid
          IFS= read -r cancel
          case "$cancel" in *'"method":"session/cancel"'*) printf '%s\n' "$cancel" > acp-cancel ;; *) exit 1 ;; esac
          # Keep stdin open without ending the turn.
          IFS= read -r ignored
          exit 1 ;;
        steer-*)
          update '{"sessionUpdate":"tool_call_update","toolCallId":"work","name":"Work","status":"in_progress"}'
          update '{"sessionUpdate":"agent_message_chunk","messageId":"first","content":{"type":"text","text":"Working."}}'
          printf '%s\n' "$$" > "$text.pid"
          IFS= read -r request
          next=$((next + 1))
          case "$request" in *'"id":'"$next"','*'"method":"session/prompt"'*) ;; *) exit 1 ;; esac
          steer=${request#*'"text":"'}
          steer=${steer%'","type":"text"}],'*}
          printf '%s\n' "$steer" >> acp-prompts
          printf '%s %s\n' "$session" "$steer" >> acp-prompt-sessions
          update '{"sessionUpdate":"user_message_chunk","messageId":"user","content":[]}'
          if [ -p acp-release ]; then read -r release < acp-release; fi
          case "$text" in
            steer-lost) exit 0 ;;
            steer-reject)
              printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32800,"message":"Not inserted"}}\n' "$next"
              update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}'
              next=$((next + 1))
              continue ;;
            steer-held) update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}' ;;
          esac
          update '{"sessionUpdate":"user_message","messageId":"steer","content":[]}'
          printf '{"jsonrpc":"2.0","id":%s,"result":{"messageId":"steer"}}\n' "$next"
          update '{"sessionUpdate":"state_update","state":"running"}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"work","status":"completed"}'
          if [ -p acp-after-steer ]; then read -r release < acp-after-steer; fi
          text="steered $$ $steer" ;;
        hold-cancel)
          printf '%s\n' "$$" > "$text.pid"
          IFS= read -r cancel
          case "$cancel" in *'"method":"session/cancel"'*) printf '%s\n' "$cancel" > acp-cancel ;; *) exit 1 ;; esac
          if [ -p acp-release ]; then read -r release < acp-release; fi
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"cancelled"}'
          continue ;;
        hold-*)
          printf '%s\n' "$$" > "$text.pid"
          if [ -p acp-release ]; then read -r release < acp-release; else read -r release; fi ;;
      esac
      if [ "$text" = choices ]; then text="$model $thinking"; fi
      update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"'"$phase: $text"'"}}'
      update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}' ;;
    *) exit 1 ;;
  esac
done
