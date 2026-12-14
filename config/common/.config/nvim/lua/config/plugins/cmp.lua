local sources = {
  { name = 'path' },
  { name = 'buffer', keyword_length = 2 },
}
local dependencies = { 'hrsh7th/cmp-path', 'hrsh7th/cmp-buffer' }

-- In offline mode we don't install plugins that need to download things at runtime.
if not vim.g.nvim_offline then
  sources = vim.list_extend({
    { name = 'copilot' },
    { name = 'nvim_lsp' },
    { name = 'nvim_lua' },
  }, sources)
  vim.list_extend(dependencies, { 'hrsh7th/cmp-nvim-lsp', 'hrsh7th/cmp-nvim-lua' })
end

return {
  {
    'hrsh7th/nvim-cmp',
    offline = true,
    event = 'InsertEnter',
    dependencies = dependencies,
    config = function()
      vim.opt.completeopt = { 'menu', 'menuone', 'noselect' }

      local cmp = require('cmp')

      cmp.setup({
        sources = sources,
        mapping = cmp.mapping.preset.insert({
          ['<C-e>'] = cmp.mapping.abort(),
          ['<C-y>'] = cmp.mapping.confirm({
            behavior = cmp.ConfirmBehavior.Insert,
            select = true,
          }),
          ['<C-d>'] = cmp.mapping.scroll_docs(-4),
          ['<C-f>'] = cmp.mapping.scroll_docs(4),
        }),
        formatting = {
          format = function(entry, vim_item)
            local menu = {
              copilot = '[Copilot]',
              nvim_lsp = '[LSP]',
              nvim_lua = '[API]',
              path = '[Path]',
              buffer = '[Buf]',
            }
            vim_item.menu = menu[entry.source.name]
            return vim_item
          end,
        },
        snippet = {
          expand = function(args)
            vim.snippet.expand(args.body)
          end,
        },
      })
    end,
  },
}
