-- Unread count in the terminal window title.
--
-- Persistent and quiet: the title is already something every terminal shows
-- and every tool rewrites, so "init.lua (2)" looks like any other editor
-- state. Off by default; it is the one place the count leaves Neovim's own
-- screen, so the user has to ask for it.

local M = {}

local saved -- { title = , titlestring = } before we touched anything
local DEFAULT = '%t%( %M%)%( (%{expand("%:~:h")})%)%a - NVIM'

---@param enabled boolean
---@param unread integer
function M.update(enabled, unread)
  if not enabled then
    return M.restore()
  end
  if not saved then
    saved = { title = vim.o.title, titlestring = vim.o.titlestring }
  end
  local base = saved.titlestring ~= '' and saved.titlestring or DEFAULT
  vim.o.title = true
  if unread and unread > 0 then
    vim.o.titlestring = base .. ' (' .. tostring(unread) .. ')'
  else
    vim.o.titlestring = base
  end
end

---Put the user's own title settings back.
function M.restore()
  if saved then
    vim.o.title = saved.title
    vim.o.titlestring = saved.titlestring
    saved = nil
  end
end

return M
