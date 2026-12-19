local title = require('quietdm.title')

return {
  ['the count is appended and the user settings come back'] = function()
    vim.o.title = false
    vim.o.titlestring = 'my title'
    title.update(true, 3)
    T.eq(vim.o.titlestring, 'my title (3)')
    T.truthy(vim.o.title)
    title.update(true, 0)
    T.eq(vim.o.titlestring, 'my title')
    title.restore()
    T.eq(vim.o.titlestring, 'my title')
    T.falsy(vim.o.title)
    vim.o.titlestring = ''
  end,

  ['disabled leaves the title alone'] = function()
    vim.o.title = false
    vim.o.titlestring = ''
    title.update(false, 5)
    T.eq(vim.o.titlestring, '')
    T.falsy(vim.o.title)
  end,
}
