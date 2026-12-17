# Values come from the approved project as data, never as shell commands.
function __nixmug_switch --on-variable PWD
    if set -q __nixmug_bin
        set -l index (contains -i -- "$__nixmug_bin" $PATH)
        if test -n "$index"
            set -eg PATH[$index]
        end
        set -eg __nixmug_bin
    end
    for key in $__nixmug_saved
        set -l saved __nixmug_saved_$key
        if set -q $saved
            set -gx $key $$saved
            set -eg $saved
        else
            set -eg $key
        end
    end
    set -g __nixmug_saved
    for row in (@MUG@ hook --environment)
        set -l parts (string split -m 1 = -- "$row")
        set -l key $parts[1]
        if test "$key" = PATH
            set -g __nixmug_bin $parts[2]
            set -gx PATH "$__nixmug_bin" $PATH
            continue
        end
        if set -qg $key
            set -qxg $key; or continue
            set -g __nixmug_saved_$key $$key
        else if set -q $key
            # Shadow exported universal variables without modifying them.
            set -qxU $key; or continue
        end
        set -ga __nixmug_saved $key
        set -gx $key "$parts[2]"
    end
end
__nixmug_switch
