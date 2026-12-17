# Restore the previous environment before entering another approved directory.
# Values read from NixMug are literal data. Never source project files.
__nixmug_switch() {
    local row key value declaration
    if [ -n "${__nixmug_bin-}" ]; then
        # Another shell tool may have prepended its own directory since entry.
        PATH=":${PATH-}:"
        PATH=${PATH/":$__nixmug_bin:"/:}
        PATH=${PATH#:}
        PATH=${PATH%:}
        unset __nixmug_bin
    fi
    for row in "${__nixmug_saved[@]-}"; do
        case $row in
            '') continue ;;
            *=*) export "$row" ;;
            *) unset "$row" ;;
        esac
    done
    __nixmug_saved=()
    while IFS= read -r row; do
        [ -n "$row" ] || continue
        key=${row%%=*}
        value=${row#*=}
        if [ "$key" = PATH ]; then
            __nixmug_bin=$value
            export PATH="$value${PATH:+:$PATH}"
            continue
        fi
        # Keep shell-local, readonly, array and integer variables intact.
        if [ -n "${ZSH_VERSION-}" ]; then
            case "${(tP)key-}" in
                scalar-export) __nixmug_saved+=("$key=${(P)key}") ;;
                '') __nixmug_saved+=("$key") ;;
                *) continue ;;
            esac
        elif declaration=$(declare -p "$key" 2>/dev/null); then
            case $declaration in
                'declare -x '*) __nixmug_saved+=("$key=${!key-}") ;;
                *) continue ;;
            esac
        else
            __nixmug_saved+=("$key")
        fi
        export "$key=$value"
    done <<< "$(@MUG@ hook --environment)"
    __nixmug_pwd=$PWD
}

if [ -n "${ZSH_VERSION-}" ]; then
    autoload -Uz add-zsh-hook
    add-zsh-hook chpwd __nixmug_switch
else
    __nixmug_prompt() {
        local status=$?
        if [ "${__nixmug_pwd-}" != "$PWD" ]; then __nixmug_switch; fi
        return "$status"
    }
    case "${PROMPT_COMMAND[*]-}" in
        *__nixmug_prompt*) ;;
        *)
            case $(declare -p PROMPT_COMMAND 2>/dev/null) in
                'declare -a '*) PROMPT_COMMAND=(__nixmug_prompt "${PROMPT_COMMAND[@]}") ;;
                *) PROMPT_COMMAND="__nixmug_prompt${PROMPT_COMMAND:+; $PROMPT_COMMAND}" ;;
            esac
            ;;
    esac
fi
__nixmug_switch
