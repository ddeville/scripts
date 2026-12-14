local ensure_installed = {
  'awk',
  'bash',
  'c',
  'cmake',
  'comment',
  'cpp',
  'css',
  'diff',
  'dockerfile',
  'fish',
  'git_config',
  'git_rebase',
  'gitattributes',
  'gitignore',
  'go',
  'gomod',
  'gosum',
  'gotmpl',
  'gowork',
  'hcl',
  'helm',
  'html',
  'java',
  'javascript',
  'json',
  'jq',
  'kotlin',
  'lua',
  'luadoc',
  'make',
  'markdown',
  'ninja',
  'objc',
  'proto',
  'python',
  'regex',
  'ruby',
  'rust',
  'sql',
  'starlark',
  'swift',
  'terraform',
  'toml',
  'typescript',
  'vim',
  'vimdoc',
  'yaml',
}

local install_dir = vim.fn.stdpath('data') .. '/site'

local function setup_treesitter()
  local treesitter = require('nvim-treesitter')
  treesitter.setup({
    install_dir = install_dir,
  })

  treesitter.install(ensure_installed)
end

local function update_treesitter()
  local treesitter = require('nvim-treesitter')
  treesitter.setup({
    install_dir = install_dir,
  })
  assert(treesitter.install(ensure_installed):wait(300000), 'Tree-sitter parser installation failed')
  assert(treesitter.update():wait(300000), 'Tree-sitter parser update failed')
end

return {
  {
    'nvim-treesitter/nvim-treesitter',
    branch = 'main',
    lazy = false,
    config = setup_treesitter,
    build = update_treesitter,
  },
}
