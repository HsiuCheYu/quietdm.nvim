-- Starts the daemon on the user's behalf.
--
-- It runs only from :QuietdmStart, which is the user asking for exactly this.
-- Every failure here is silent for the same reason a failed connect is
-- (docs/design/02-architecture.md section 4): the only trace is the debug log.

local log = require('quietdm.log')

local uv = vim.uv or vim.loop

local M = {}

---Directory two levels above lua/quietdm/, where `make build` leaves quietdmd.
---@return string
local function plugin_root()
  local src = debug.getinfo(1, 'S').source:sub(2)
  return vim.fn.fnamemodify(src, ':p:h:h:h')
end

---Locate the daemon binary: explicit setting, the plugin checkout, then PATH.
---@param cfg table quietdm.Config
---@return string|nil
function M.find(cfg)
  local opt = cfg.daemon and cfg.daemon.cmd
  if opt and opt ~= '' then
    local path = vim.fn.exepath(vim.fn.expand(opt))
    return path ~= '' and path or nil
  end
  local local_bin = plugin_root() .. '/quietdmd'
  if vim.fn.executable(local_bin) == 1 then
    return local_bin
  end
  local path = vim.fn.exepath('quietdmd')
  return path ~= '' and path or nil
end

---Spawn the daemon detached, so it outlives this Neovim.
---@param cfg table
---@param sock string
---@return boolean started
function M.spawn(cfg, sock)
  local bin = M.find(cfg)
  if not bin then
    log.warn('daemon: quietdmd not found (run `make build`)')
    return false
  end
  local cmd = { bin }
  if cfg.socket and cfg.socket ~= '' then
    vim.list_extend(cmd, { '-socket', sock })
  end
  local args = cfg.daemon and cfg.daemon.args
  if type(args) == 'table' then
    vim.list_extend(cmd, args)
  end
  local ok, job = pcall(vim.fn.jobstart, cmd, { detach = true })
  if not ok or job <= 0 then
    log.warn('daemon: could not spawn ' .. bin)
    return false
  end
  log.debug('daemon: spawned ' .. bin)
  return true
end

---Start the daemon unless something already answers on the socket.
---@param cfg table
---@param sock string
---@param done fun(spawned: boolean)|nil
function M.ensure(cfg, sock, done)
  done = done or function() end
  if cfg.daemon and cfg.daemon.autostart == false then
    return done(false)
  end
  local pipe = uv.new_pipe(false)
  pipe:connect(sock, function(err)
    pipe:close()
    vim.schedule(function()
      if not err then
        return done(false)
      end
      done(M.spawn(cfg, sock))
    end)
  end)
end

return M
