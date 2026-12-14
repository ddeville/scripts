local root = vim.fn.stdpath('data') .. '/lazy/'
local lazypath = root .. 'lazy.nvim'

if not vim.uv.fs_stat(lazypath .. '/lua/lazy/init.lua') then
  -- Don't attempt to clone lazy when running in offline mode.
  if vim.g.nvim_offline then
    return
  end

  vim.fn.system({
    'git',
    'clone',
    '--filter=blob:none',
    'https://github.com/folke/lazy.nvim.git',
    '--branch=stable', -- latest stable release
    lazypath,
  })
end
vim.opt.rtp:prepend(lazypath)

local spec = {
  { 'folke/lazy.nvim', tag = 'stable', offline = true },
  { import = 'config.plugins' },
}
local opts = {
  change_detection = {
    enabled = true,
    notify = false,
  },
  checker = {
    enabled = false,
  },
  ui = {
    size = { width = 0.8, height = 0.8 },
    border = 'solid',
  },
}

if vim.g.nvim_offline then
  local function installed(name)
    return vim.fn.isdirectory(root .. name) == 1
  end

  opts.local_spec = false
  opts.install = { missing = false }
  opts.rocks = { enabled = false }
  opts.defaults = {
    cond = function(plugin)
      -- Top-level plugins opt in. Lazy keeps dependencies of the selected plugins.
      if not plugin.offline and not plugin._.dep then
        return false
      end
      return installed(plugin.name) and vim.iter(plugin.dependencies or {}):all(installed)
    end,
  }
end

require('lazy').setup(spec, opts)
