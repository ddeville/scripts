-- Resolve the offline spec without starting plugins or filtering out missing checkouts.
local config = assert(arg[1])
local root = vim.fn.stdpath('data') .. '/lazy'
vim.opt.rtp = { config, root .. '/lazy.nvim', vim.env.VIMRUNTIME }
vim.g.nvim_offline = true

local lazy = require('config.lazy')
require('lazy.core.config').setup({
  defaults = { cond = lazy.offline },
  performance = { rtp = { reset = false } },
})
local spec = require('lazy.core.plugin').Spec.new(lazy.spec, { pkg = false })
assert(#spec.notifs == 0, vim.inspect(spec.notifs))

local lock = vim.json.decode(table.concat(vim.fn.readfile(config .. '/lazy-lock.json'), '\n'))
local plugins = {}
for name in pairs(spec.plugins) do
  plugins[name] = assert(lock[name] and lock[name].commit, 'missing lock for ' .. name)
end
io.write(vim.json.encode({ root = root, plugins = plugins }))
