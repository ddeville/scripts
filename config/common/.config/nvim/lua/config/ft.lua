vim.filetype.add({
  filename = {
    Brewfile = 'brewfile',
    Tiltfile = 'tiltfile',
    ['go.work'] = 'gowork',
  },
  pattern = {
    ['.*%.Tiltfile'] = 'tiltfile',
    ['.*%.gotmpl'] = 'gotmpl',
    ['.*%.go%.tmpl'] = 'gotmpl',
    ['.*/templates/.*%.tpl'] = 'helm',
    ['.*/templates/.*%.ya?ml'] = 'helm',
    ['helmfile.*%.ya?ml'] = 'helm',
  },
})

-- Use existing parsers for custom filetypes.
vim.treesitter.language.register('starlark', { 'tiltfile' })
vim.treesitter.language.register('ruby', { 'brewfile' })
vim.treesitter.language.register('terraform', { 'terraform-vars' })
vim.treesitter.language.register('go', { 'gowork' })

vim.api.nvim_create_autocmd('FileType', {
  group = vim.api.nvim_create_augroup('TreesitterHighlight', { clear = true }),
  callback = function(args)
    pcall(vim.treesitter.start, args.buf)
  end,
})
