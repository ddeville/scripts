vim.g.nvim_offline = vim.env.NVIM_OFFLINE == '1' or vim.uv.fs_stat(vim.fn.stdpath('config') .. '/.offline') ~= nil

if vim.env.SSH_TTY and not vim.env.WAYLAND_DISPLAY then
  vim.g.clipboard = 'osc52'
end

require('config.ft')
require('config.mappings')

-- Install plugins after mappings to make sure that plugins don't end up using old wrong ones...
require('config.lazy')

require('config.settings')
