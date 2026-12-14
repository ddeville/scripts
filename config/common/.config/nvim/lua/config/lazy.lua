local M = {}

M.spec = {
  { 'folke/lazy.nvim', tag = 'stable', offline = true },
  { import = 'config.plugins' },
}

-- Top-level plugins opt in. Lazy keeps dependencies of the selected plugins.
function M.offline(plugin)
  return plugin.offline or plugin._.dep
end

function M.setup()
  local root = vim.fn.stdpath('data') .. '/lazy'
  local bundle = vim.fn.stdpath('config') .. '/.offline'
  if vim.fn.isdirectory(bundle) == 1 then
    root = vim.fn.resolve(bundle)
  end

  local lazypath = root .. '/lazy.nvim'
  if not vim.uv.fs_stat(lazypath .. '/lua/lazy/init.lua') then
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

  local opts = {
    root = root,
    local_spec = false,
    rocks = {
      enabled = false,
    },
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
      return vim.fn.isdirectory(root .. '/' .. name) == 1
    end

    opts.install = { missing = false }
    opts.defaults = {
      cond = function(plugin)
        return M.offline(plugin) and installed(plugin.name) and vim.iter(plugin.dependencies or {}):all(installed)
      end,
    }
  end

  require('lazy').setup(M.spec, opts)
end

return M
