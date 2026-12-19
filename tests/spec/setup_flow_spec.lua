local config = require('quietdm.config')
local setup_flow = require('quietdm.setup')

local function script()
  local path = vim.fn.tempname()
  vim.fn.writefile({
    '#!/bin/sh',
    [[echo '{"t":"title","msg":"hello"}']],
    [[echo '{"t":"login","state":"need_input"}']],
    'read line',
    [[case "$line" in *COOKIE-TEXT*) echo '{"t":"result","ok":true}';; *) echo '{"t":"result","ok":false,"error":"bad"}';; esac]],
  }, path)
  vim.fn.setfperm(path, 'rwx------')
  return path
end

return {
  ['the config path follows XDG_CONFIG_HOME'] = function()
    local old = vim.env.XDG_CONFIG_HOME
    vim.env.XDG_CONFIG_HOME = '/x/cfg'
    T.eq(setup_flow.config_path(), '/x/cfg/quietdm/config.toml')
    vim.env.XDG_CONFIG_HOME = old
  end,

  ['clipboard text reaches the setup process and its verdict comes back'] = function()
    local cfg = config.build({ daemon = { cmd = script() } })
    local confirm, notify, getreg = vim.fn.confirm, vim.notify, vim.fn.getreg
    vim.fn.confirm = function() return 1 end
    vim.notify = function() end
    vim.fn.getreg = function() return 'COOKIE-TEXT' end
    local verdict
    setup_flow.run(cfg, function(ok) verdict = ok end)
    vim.wait(3000, function() return verdict ~= nil end)
    vim.fn.confirm, vim.notify, vim.fn.getreg = confirm, notify, getreg
    T.eq(verdict, true)
  end,
}
