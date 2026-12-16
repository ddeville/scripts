# Resolve the link once so a running shell keeps using one bundle.
set -l devbox_hook (path resolve (status filename))
set -l devbox_root (path dirname (path dirname "$devbox_hook"))
set -gp fish_function_path "$devbox_root/functions"
set -gp fish_complete_path "$devbox_root/completions"

for snippet in "$devbox_root"/conf.d/*.fish
    if test "$snippet" != "$devbox_hook"
        source "$snippet"
    end
end

if test -f "$devbox_root/config.fish"
    source "$devbox_root/config.fish"
end
