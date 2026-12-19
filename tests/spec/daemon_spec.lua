local config = require('quietdm.config')
local daemon = require('quietdm.daemon')

return {
  ['an explicit cmd is used when it is executable'] = function()
    local cfg = config.build({ daemon = { cmd = '/bin/sh' } })
    T.eq(daemon.find(cfg), vim.fn.exepath('/bin/sh'))
  end,

  ['an explicit cmd that does not exist finds nothing'] = function()
    local cfg = config.build({ daemon = { cmd = '/nonexistent/quietdmd' } })
    T.eq(daemon.find(cfg), nil)
  end,

  ['autostart = false never spawns'] = function()
    local cfg = config.build({ daemon = { autostart = false, cmd = '/bin/sh' } })
    local spawned = 'unset'
    daemon.ensure(cfg, '/tmp/quietdm-none.sock', function(s) spawned = s end)
    T.eq(spawned, false)
  end,
}
