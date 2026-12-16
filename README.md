# NixMug CLI

NixMug は、Apple Silicon Mac でソフトの導入元や更新候補をまとめて確認し、Nix を使って CLI の版を管理するツールです。`mug` と `nixmug` は同じコマンドです。

## 必要なもの

- Go 1.22以上
- Apple Silicon Mac。既存のNix CLIは再利用します。Nixがない場合は `mug setup` または初回 `mug install` が導入内容を説明し、同意後に公式installerを取得します。

NixMug はNixのユーザー設定を書き換えず、Nix CLIの子プロセスに限って `nix-command` と `flakes` を有効にします。

## Nix の初回導入

まず `mug setup` を実行するか、そのまま `mug install ripgrep` を実行してください。PATH上と標準配置先のNixを探して再利用します。既存導入の一部または状態不明の痕跡がある場合は再導入せず、状態確認を案内します。

未導入の場合は同意前に、`/nix` のAPFS store、`/etc/synthetic.conf` と `/etc/fstab` のmount設定、Nix build users/group、launchd daemon、および管理者認証が必要であることを表示します。拒否または入力終了時は変更しません。同意後、[Nix 2.36.0 の公式 Apple Silicon installer](https://releases.nixos.org/nix/nix-2.36.0/nix-installer-aarch64-darwin) をHTTPSで取得し、SHA-256 `ccb2ba98a044ec0725ae197206595ab25d2821a7680557203f763e2f19e3aac2` を照合してから起動します。NixMugは `sudo` を自動入力せず、installer自身の確認を省略しません。

導入失敗・中断・CLI確認失敗の記録が残っている場合、NixMugはinstallerを再実行しません。現在の状態を確認し、[Nix公式の復旧手順](https://nix.dev/manual/nix/2.36/installation/uninstall.html)を参照してください。導入方法は[Nix公式macOS手順](https://nix.dev/manual/nix/2.36/installation/installing-binary)です。

## インストール

リポジトリのルートで実行します。

```sh
./install.sh
```

ビルドした CLI の配置先は `$HOME/.local/share/nixmug/cli/nixmug` です。`$HOME/.local/bin/nixmug` から起動できるシンボリックリンクを作ります。既存の `mug` と競合しない場合に限り、`$HOME/.local/bin/mug` にもリンクを作ります。競合時は既存の `mug` を残し、`nixmug` の利用方法を案内します。シェル設定の自動変更はしません。

`~/.local/bin` が PATH にない場合、インストーラーは追加方法を表示します。インストーラーはシェル設定を変更しません。現在のシェルだけで使う場合は、次のコマンドを実行してください。新しいターミナルでも使うには、表示された行をシェルの起動設定へ手動で追加します。

```sh
# zsh
export PATH="$HOME/.local/bin:$PATH"

# fish
set -gx PATH "$HOME/.local/bin" $PATH
```

## 使い方

`mug` と `nixmug` は同じユーザー単位の状態を使います。`mug` が使えない場合は `nixmug` を使ってください。

```sh
mug setup
mug install ripgrep fd
mug install nodejs@22 --as node22          # 主コマンドを node22 で公開
mug install nodejs@22.1.0 --as node2210    # 22.1.0 を別名で固定
mug list
mug list --all           # Mac 上のほかの管理元も含めて表示
mug update               # 更新候補や重複を確認
mug update codex rg      # 複数の名前やコマンドに絞って確認
mug doctor codex
mug migrate codex
mug migrate codex --from /opt/homebrew/bin/codex --to codex
mug upgrade ripgrep
mug upgrade              # NixMug 管理下の全パッケージ
mug upgrade --all        # NixMug 管理下の全パッケージ
mug sync
mug app list
mug app install NAME
mug app install ./Example.dmg
mug app install https://example.com/Example.dmg
mug app import /Applications/Example.app --from cask:example
mug app adopt NAME
mug app sync [NAME]
mug run ripgrep --version
mug remove ripgrep fd
```

`mug update` は [導入元と更新候補の一括確認](docs/updates.md) を行います。Home Manager、Homebrew、App Store、アプリ内更新なども調べます。ソフトや設定は変更しません。

`install` と `remove` には複数のパッケージ名を指定できます。`mug upgrade` は NixMug に登録した CLI を更新します。対象名を省略するか `--all` を付けると、固定版を除く登録済みの CLI が対象です。既存の `rg` などと競合する場合、既存コマンドを上書きしたり実行先を自動で切り替えたりしません。

`mug app list` はアプリ別DMG定義とNixMugが記録したアプリの状態を表示し、`mug app install NAME` はサイズ・SHA-256（任意の公表SHA-512）、bundle ID/version/build、アーキテクチャ、最低OS、署名情報を照合してから配置します。管理アプリの状態では、起動中コード・配置先のディスク版・Nixから復元できる記録版を分けて示します。起動中コードはPIDに対応する署名情報のCDHashを既知の記録と照合し、ディスク上のInfo.plistだけから起動版を推測しません。旧記録、複数プロセス、別パス、署名やCDHashの照合不能は「不明」または「未検証」と表示します。検出は管理記録にあるbundle IDとパスだけを使い、ネット照会やアプリ起動はしません。トップレベルの `mug list` と `mug sync` でも状態を表示します。`mug app sync [NAME]` は差分を表示し、記録版と完全一致する場合は何も変更せず成功します。既存bundleは自動で置き換えません。`mug app adopt NAME` は管理記録のNix固定DMGを再検証し、そのDMG内の署名済みアプリからSparkleまたはElectron generic HTTPSの更新設定を読みます。Nani/Pacoは従来の組み込み公式feed経路を使い、他の管理済みアプリは固定DMG内に対応する署名済み設定がある場合に限り採用できます。Sparkleでは `SURequireSignedFeed` が省略された場合に既定値falseを使います。trueならfeed署名を必須にし、feed署名が提示されれば設定にかかわらず検証します。DMGのEd25519署名は常に必須です。Electronではgeneric HTTPS feedのサイズ・SHA-512を照合します。どちらもDeveloper ID署名、bundle ID/version/build/アーキテクチャとアプリ全体のファイルおよびsymlinkを照合した後、自己更新版を復元対象に採用します。設定や署名方式が未対応または不完全な場合は拒否します。外部.appを記録した場合、adoptとrestoreはその.app自体を書き換えません。直前の復元可能版を1世代保持します。自己更新版と起動中コードの別パス・照合不能はadoptで取り込まず、終了後に再確認します。配置先は `~/Applications/NixMug` で、欠損した管理対象だけを `mug app sync [NAME]` で復元します。

`mug app import /Applications/Example.app [--from cask:TOKEN|catalog:NAME|DMG]` は一意な公式配布元を特定し、既存.appと配布DMGのbundle ID、版/build、Developer ID Team、署名済みCDHash、bundle全体digestが一致する場合だけ、確認後に復元用DMGをNix管理へ登録します。外部.appは読み取り専用で、移動・複製・更新・削除しません。`sync` は一致時に成功no-opとなり、差分や欠損があっても外部.appを置き換えません。`restore` はNix store内の再検証済みDMG pathを示し、外部.appへは書き込みません。

組込み定義にない `mug app install NAME` は、Homebrewを導入・実行せず、Homebrew公式APIの署名済みCaskカタログから同じtokenの候補を読み取ります。現在のmacOSとApple Siliconに対応し、SHA-256がある単一DMG・単一.appだけを扱います。Cask Rubyは評価・実行せず、preflight/postflightなどの追加処理、複数のインストールartifact、特殊なURL条件などは拒否します。DMGを完全照合してから読み取り専用で展開し、Developer ID署名、Team、bundle識別情報を検証します。配置前に取得元・ハッシュ・版・署名主体・配置先を表示し、`yes` の確認後にだけNix固定入力とNixMug管理先を作成します。既存の項目や管理記録は上書きしません。Cask由来のtokenと署名済metadataのSHA-256は管理記録に保存し、`list`、`sync`、`restore` で確認できます。通常のオフライン復元は記録済みNix入力を使います。候補形式は[Homebrew Cask API](https://formulae.brew.sh/docs/api/)と[Cask Cookbook](https://docs.brew.sh/Cask-Cookbook)、署名APIの説明は[Homebrew Security and Supply Chain](https://github.com/Homebrew/brew/blob/main/docs/Homebrew-Security-and-Supply-Chain.md)、署名鍵は[Homebrew公式公開鍵](https://github.com/Homebrew/brew/blob/main/Library/Homebrew/api/homebrew-1.pem)を参照してください。

`mug app install ./Example.dmg` と `mug app install https://example.com/Example.dmg` は、通常の単一DMGからApple Silicon対応のDeveloper ID署名済み.appを検証します。ローカルDMGはsymlinkを拒否して一時コピーとSHA-256を作り、HTTPS URLはpublic HTTPS取得層で取得します。これらはHomebrewや公式配布元として表示せず、実際の入力元、Team ID、bundle ID、版/build、hash、保存・配置内容を表示します。利用者が `yes` と答えた後にだけNix storeと管理先へ登録します。ローカル入力はNix store内の固定DMGからネットワークなしで復元でき、元ファイルは必要ありません。直接指定URLの再取得は同じURLから取得したDMGのSHA-256と署名・bundle情報が記録と一致する場合に限ります。

`mug app restore NAME` は、現在の記録版と配置済みbundleが完全一致すると確認できる場合の再確認コマンドです。以前の版へ戻す操作は `mug app restore NAME --previous` で明示します。現在版と復元先版を表示し、`yes` の入力後にだけ置き換えます。起動中・状態不明・自己更新版未採用・署名や内容の不一致・同一volume swap非対応では中止します。復元では`.app` bundleだけを切り替え、ユーザーデータや他のパスを変更しません。Nix固定入力とbundle内容を再照合し、直前版は次の復元可能版として保持します。記録保存後に逆交換ができない中断時は両bundleと復旧journalを残し、以後のapp変更を止めて手動復旧を案内します。既存bundleを暗黙に置き換えず、自己更新版を戻す場合はまず `adopt` で検証・採用してください。

Kagamina ClientはmacOS向けsource targetを確認しましたが、公式の独立配布物は確認できていません。調査根拠と未確認事項は[アプリ配布調査](docs/apps.md#kagamina-client)に記載しています。

バージョン指定に `--as COMMAND` を付けると、Nix の主コマンドだけを別名で公開します。たとえば `mug install nodejs@22 --as node22` は `node22` を追加し、通常の `node`、`npm`、`npx` やPATH上の候補を変更しません。別名の管理単位はパッケージ名と独立し、別名の競合、予約名、不明または実行できない主コマンド、公開先やPATH上の既存コマンドとの衝突があれば、既存の項目と実行先を残して失敗します。

別名は `list`、`doctor`、`run`、`upgrade`、`sync`、`remove` で管理名として指定できます。`upgrade node22` と `upgrade --all` は指定系列内の版へ更新します。完全一致の固定版は個別・一括のどちらでも更新をスキップし、`sync` は各別名の記録版を再構築します。`remove node22` はその別名だけを削除し、他の別名や通常コマンドの実行先は変えません。

`mug doctor COMMAND` は、管理記録とPATH上の候補を読み取り専用で調べます。候補の優先順、同じ実体を指すリンク、導入元、特定できるバージョン、記録との食い違いを表示し、確認に使えるコマンドを案内します。別名を管理記録から特定できない場合は「不明」と表示し、対象コマンドの登録がない場合とは区別します。調査対象のコマンドを起動せず、ユーザー状態も変更しません。

`mug migrate COMMAND` は、PATH上で見つかったnpmグローバル候補から移行元を選ぶ読み取り専用プレビューです。候補が複数ある場合は `--from` に候補のbin絶対パスを指定してください。Nix属性はコマンド名と同じものを使い、異なる場合は `--to ATTRIBUTE` で指定します（例: `@openai/codex` の `codex`、`hello` の `hello`）。プレビューは候補のprefix・npmパッケージ名・バージョン、移行後も残す候補、PATH上で選ばれる予定のパス、実行と復旧の注意を表示します。Nixで準備した実際の版とnpmの版を表示し、比較可能な安定した数値版ではNix側が古い場合に切替前の再確認を求めます。比較できない場合は「不明」と表示します。対象コマンドやnpmは起動せず、ファイル・設定・管理状態を変更しません。npm package自体は残し、切り替えるのはコマンド入口だけです。実際の切替には `--apply` と対話での `yes` が必要です。拒否または入力がない場合は変更しません。移行したパッケージを `mug remove` すると、元のnpm binリンクとpackageの所有を確認し、元パスが空いている場合にリンクを復元します。元パスに別の項目がある場合は上書きせず、removeを中止します。`mug install` でnpm候補と衝突した場合は、候補を選ぶ `mug migrate` の実行例を表示します。Nix build 完了後、状態を保存する前に強制終了すると、管理記録に未登録の GC root が残る場合があります。

`mug list` は記録した nixpkgs revision と、PATH上で選ばれる候補の実バージョンを分けて表示します。`mug upgrade` は更新後と最新版だった場合の両方でPATHを再確認します。管理記録と選択候補が異なる場合は `mug doctor COMMAND` とPATHの確認方法を案内します。

管理名ごとに、現在版と異なる版へ更新が成功した場合だけ、直前の異なる版を1つ保持します。GC root はロックファイルとは別に保持し、次の異なる版への更新成功時に古い履歴rootを整理します。`sync`、失敗した更新、同じ版の再構築では履歴を変更しません。`mug rollback NAME` は最新の nixpkgs を問い合わせず、保持した直前版へ切り替えます。rootがなくなっている場合は記録したrevisionと属性で再構築し、取得できない場合は現在版と記録を維持して失敗します。rollbackが成功すると現在版と直前版が入れ替わり、もう一度rollbackすると元へ戻せます。通常のupgradeは比較できる安定した数値版の意図しないダウングレードを拒否します。`remove` は現在版と履歴版のrootを整理します。状態を保存した後のroot整理に失敗した場合は状態更新を維持し、残ったパスを案内します。Nix store全体のGCは自動実行せず、rootがなくなった出力はNix側のGC対象になります。

`name@22` は指定したメジャー系列で導入し、`upgrade` では系列内の版を使います。`name@22.1.0` は完全一致で固定され、更新対象から除外します。現行 nixpkgs で版を確認できる属性に加え、固定版は確認済みの公開カタログから選びます。カタログ未収録の過去版や、版を確認できない属性は導入せず、既存の状態を保ちます。固定版カタログには [nodejs 22.1.0](https://github.com/NixOS/nixpkgs/blob/8a9a1e6369d83265d9a21dc62ced894b3e08edb4/pkgs/development/web/nodejs/v22.nix)、[nodejs 22.24.0](https://github.com/NixOS/nixpkgs/blob/72a34294124e3cd4456561593ca31c92dfe2faa2/pkgs/development/web/nodejs/v22.nix)、[ripgrep 14.1.1](https://github.com/NixOS/nixpkgs/blob/50ab793786d9de88ee30ec4e4c24fb4236fc2674/pkgs/by-name/ri/ripgrep/package.nix)、[hello 2.12.1](https://github.com/NixOS/nixpkgs/blob/50ab793786d9de88ee30ec4e4c24fb4236fc2674/pkgs/by-name/he/hello/package.nix) を収録しています。

GitHub APIの利用上限でNixが最新版を取得できなかった場合に限り、Gitがあれば同じ公開リポジトリの `nixpkgs-unstable` ブランチを `git ls-remote` で1回確認します。別チャンネルへは切り替えず、Gitがない場合や確認に失敗した場合はエラーを表示し、パッケージのビルドはNixが行います。

状態はユーザー単位です。ロックファイルは `$HOME/.local/share/nixmug/nixmug.lock` にあります。GC ルートも同じデータ領域で管理します。旧試作の `nixbrew.lock` と `.nixbrew/` は新しい状態に移行せず、別の状態として残します。フォルダ単位管理の設計は[フォルダ単位の管理設計](docs/project-management.md)を参照してください。以前のロック形式は読み込めますが、次の正常な保存時に現在の形式へ更新します。更新後のロックは古いCLIでは読めないため、同じロックを使うCLIを旧版へ戻さないでください。

## OrbStackでのLinux arm64確認

ホストの作業ディレクトリはマウントせず、コンテナに渡すのは一時ビルドした `nixmug` バイナリだけです。`/nix` は匿名ボリュームです。コンテナ内の `.bash_profile` に PATH を一度設定し、各 `docker exec` は新しいログインシェルで起動します。終了時には専用コンテナ、匿名ボリューム、一時ファイルを削除します。使用イメージのタグは[Docker Hub](https://hub.docker.com/r/nixos/nix/tags)で確認してください。

```sh
set -eu
tmpdir=$(mktemp -d)
container="nixmug-smoke-$(basename "$tmpdir")"
cleanup() {
  docker --context orbstack rm -f -v "$container" >/dev/null 2>&1 || true
  rm -rf "$tmpdir"
}
trap cleanup EXIT

GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o "$tmpdir/nixmug" .
docker --context orbstack run -d --platform linux/arm64 --name "$container" \
  --mount type=volume,destination=/nix \
  --env 'NIX_CONFIG=experimental-features = nix-command flakes' \
  --entrypoint bash nixos/nix:latest-arm64 \
  -c 'while :; do sleep 3600; done'
docker --context orbstack cp "$tmpdir/nixmug" "$container":/tmp/nixmug
docker --context orbstack exec "$container" bash -c 'umask 077; mkdir -p "$HOME/.local/bin" /tmp/nixmug-first /tmp/nixmug-second; ln -s /tmp/nixmug "$HOME/.local/bin/nixmug"; ln -s /tmp/nixmug "$HOME/.local/bin/mug"'
docker --context orbstack exec "$container" bash -c 'umask 077; printf "export PATH=\"\$HOME/.local/bin:\$PATH\"\n" >> "$HOME/.bash_profile"'
docker --context orbstack exec -w /tmp/nixmug-first "$container" bash -lec 'mug install ripgrep'
docker --context orbstack exec -w /tmp/nixmug-second "$container" bash -lec 'rg --version'
docker --context orbstack exec -w /tmp/nixmug-second "$container" bash -lec 'nixmug list'
docker --context orbstack exec -w /tmp/nixmug-second "$container" bash -lec 'mug upgrade ripgrep'
docker --context orbstack exec -w /tmp/nixmug-second "$container" bash -lec 'mug remove ripgrep'
docker --context orbstack exec -w /tmp/nixmug-second "$container" bash -lec '! command -v rg >/dev/null 2>&1'
```

`set -e` により途中の失敗で手順を止めます。最後の確認は、削除後に `rg` が解決されない場合だけ成功します。この新規コンテナでは既存の `rg` との競合は確認しません。macOS実機の確認項目はDarwin arm64向けビルド、ホストのNix CLIとの連携、既存コマンドとの競合、ファイル権限、ロックの動作です。
