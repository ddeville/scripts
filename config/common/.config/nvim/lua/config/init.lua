vim.g.nvim_offline = vim.env.NVIM_OFFLINE == '1' or vim.uv.fs_stat(vim.fn.stdpath('config') .. '/.offline') ~= nil

require('config.ft')
require('config.mappings')

-- Install plugins after mappings to make sure that plugins don't end up using old wrong ones...
require('config.lazy').setup()

require('config.settings')
