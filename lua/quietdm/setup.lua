-- First-run setup, driven from inside Neovim.
--
-- Everything here happens because the user typed :QuietdmStart and then
-- answered a question, so reporting progress with vim.notify is not the
-- unprompted pop-up invariant I3 forbids. It is the only file allowed to use
-- vim.notify, and only for setup. Messages from the chat never come through
-- here (docs/design/01-covert-model.md section 7).
--
-- The work itself is `quietdmd setup --json`: one JSON event per line on
-- stdout, and for the one thing only the user has, a request on stdout and a
-- {"input": "..."} line back on stdin.

local daemon = require('quietdm.daemon')
local log = require('quietdm.log')

local M = {}

local running = false

local function notify(msg, level)
  vim.notify('quietdm: ' .. msg, level or vim.log.levels.INFO)
end

---Say something to the user. For answers to a :QuietdmStart they just typed.
M.notify = notify

---Where quietdmd setup writes config.toml (mirrors internal/config).
---@return string
function M.config_path()
  local base = vim.env.XDG_CONFIG_HOME
  if not base or base == '' then
    base = vim.fn.expand('~/.config')
  end
  return base .. '/quietdm/config.toml'
end

---True when setup has already produced a config.
---@return boolean
function M.is_done()
  return vim.uv.fs_stat(M.config_path()) ~= nil
end

---Ask for the Instagram login. The clipboard is read only when the user says
---it is ready, and its content is passed on untouched and never logged.
---@param send fun(input: string)
---@param abort fun()
local function ask_login(send, abort)
  local text = [[Instagram 登入：
1. 在瀏覽器登入 instagram.com，開發者工具 → Network → 對任一 instagram.com 請求「Copy as cURL」
2. 複製後按「貼上」]]
  local choice = vim.fn.confirm(text, '&貼上（讀取剪貼簿）\n&取消', 1)
  if choice ~= 1 then
    return abort()
  end
  local input = vim.fn.getreg('+')
  if input == '' then
    input = vim.fn.getreg('*')
  end
  if input == '' then
    notify('剪貼簿是空的', vim.log.levels.WARN)
    return ask_login(send, abort)
  end
  send(input)
end

---Run setup. Calls on_done(ok) when it ends.
---@param cfg table quietdm.Config
---@param on_done fun(ok: boolean)|nil
function M.run(cfg, on_done)
  on_done = on_done or function() end
  if running then
    return
  end
  local bin = daemon.find(cfg)
  if not bin then
    notify('找不到 quietdmd，請先執行 make build', vim.log.levels.ERROR)
    return on_done(false)
  end
  local ok_confirm = vim.fn.confirm(
    'quietdm 還沒設定。要現在自架 Matrix 與 Instagram bridge 嗎？\n（需要 Docker，會下載映像檔並在背景執行容器；資料只放在本機）',
    '&設定\n&取消',
    2
  )
  if ok_confirm ~= 1 then
    return on_done(false)
  end

  running = true
  local job
  local result = { ok = false }
  local buffer = ''

  local function handle(ev)
    if ev.t == 'title' then
      notify(ev.msg)
    elseif ev.t == 'step' and ev.state == 'start' then
      notify(ev.msg .. '…')
    elseif ev.t == 'step' and ev.state == 'fail' then
      log.error('setup step failed: ' .. tostring(ev.msg) .. '\n' .. tostring(ev.log))
      notify(ev.msg .. ' 失敗（細節見 :QuietdmDebug）', vim.log.levels.ERROR)
    elseif ev.t == 'warn' then
      notify(ev.msg, vim.log.levels.WARN)
    elseif ev.t == 'note' or ev.t == 'skip' then
      log.debug('setup: ' .. tostring(ev.msg))
    elseif ev.t == 'bot' then
      log.debug('setup bot: ' .. tostring(ev.msg))
    elseif ev.t == 'login' and ev.state == 'need_input' then
      vim.schedule(function()
        ask_login(function(input)
          vim.fn.chansend(job, vim.json.encode({ input = input }) .. '\n')
        end, function()
          pcall(vim.fn.jobstop, job)
        end)
      end)
    elseif ev.t == 'result' then
      result = ev
    end
  end

  local function on_stdout(_, data)
    -- jobstart splits on newlines; the first and last elements may be partial.
    for i, chunk in ipairs(data) do
      buffer = buffer .. chunk
      if i < #data then
        local line = buffer
        buffer = ''
        if line ~= '' then
          local ok, ev = pcall(vim.json.decode, line)
          if ok and type(ev) == 'table' then
            vim.schedule(function() handle(ev) end)
          end
        end
      end
    end
  end

  job = vim.fn.jobstart({ bin, 'setup', '--json' }, {
    stdin = 'pipe',
    on_stdout = on_stdout,
    on_stderr = function(_, data)
      for _, l in ipairs(data) do
        if l ~= '' then
          log.debug('setup stderr: ' .. l)
        end
      end
    end,
    on_exit = function()
      vim.schedule(function()
        running = false
        if result.ok then
          notify('設定完成，已登入 Instagram')
        else
          notify('設定沒有完成：' .. tostring(result.error or '已取消'), vim.log.levels.ERROR)
        end
        on_done(result.ok == true)
      end)
    end,
  })
  if job <= 0 then
    running = false
    notify('無法執行 quietdmd setup', vim.log.levels.ERROR)
    on_done(false)
  end
end

return M
