# nixbrew

NixMug で目指す機能と初版の対象範囲は、[NixMug の要件定義案](REQUIREMENTS.md) にまとめています。以下の説明とコマンド例は、旧名称 `nixbrew` の現行プロトタイプを対象とし、状態はコマンドを実行したディレクトリごとに管理します。

## 必要なもの

- Go 1.22以上（ビルド時）
- macOSまたはLinux上のNix CLI。`nix-command`と`flakes`を有効にしてください。詳しくは[Nix CLIの公式ドキュメント](https://nix.dev/manual/nix/latest/command-ref/new-cli/nix)を参照してください。

## ビルドと使い方

```sh
go build -o nixbrew .

./nixbrew install hello ripgrep
./nixbrew run ripgrep --version
./nixbrew list
./nixbrew upgrade                 # 名前を省略すると全パッケージ
./nixbrew upgrade hello ripgrep   # 指定したパッケージ
./nixbrew upgrade --all           # 全パッケージ
./nixbrew remove hello ripgrep
./nixbrew sync
```

`run`はNixの`nix run`に処理を委ねます。実行可能なパッケージが必要です。

## OrbStackでのLinux arm64確認

Linux arm64上の基本動作を確認する手順です。ホストの作業ディレクトリはコンテナにマウントせず、一時ビルドしたバイナリだけを`docker cp`で渡します。`/nix`には匿名ボリュームを割り当てます。終了時には専用コンテナ、匿名ボリューム、一時ビルドファイルを削除する設定です。使用するイメージタグは[Docker Hub](https://hub.docker.com/r/nixos/nix/tags)を参照してください。

```sh
set -eu
tmpdir=$(mktemp -d)
container="nixbrew-smoke-$(basename "$tmpdir")"
cleanup() {
  docker rm -f -v "$container" >/dev/null 2>&1 || true
  rm -rf "$tmpdir"
}
trap cleanup EXIT

GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o "$tmpdir/nixbrew" .
docker run -d --platform linux/arm64 --name "$container" \
  --mount type=volume,destination=/nix \
  --env 'NIX_CONFIG=experimental-features = nix-command flakes' \
  --entrypoint bash nixos/nix:latest-arm64 \
  -c 'while :; do sleep 3600; done'
docker cp "$tmpdir/nixbrew" "$container":/tmp/nixbrew
docker exec "$container" mkdir -p /tmp/nixbrew-check /tmp/nixbrew-copy
docker exec -w /tmp/nixbrew-check "$container" /tmp/nixbrew install hello ripgrep
docker exec -w /tmp/nixbrew-check "$container" /tmp/nixbrew list
docker exec -w /tmp/nixbrew-check "$container" /tmp/nixbrew run ripgrep --version
docker exec "$container" cp /tmp/nixbrew-check/nixbrew.lock /tmp/nixbrew-copy/nixbrew.lock
docker exec -w /tmp/nixbrew-copy "$container" /tmp/nixbrew sync
```

この手順の対象はLinux arm64上のCLIとNix連携です。macOS実機固有の確認項目は、Darwin arm64向けビルド、ホストのNix CLIとの連携、ストアとGC root、ファイル権限、ロックの動作です。

## 動作

パッケージ名には、`nixpkgs-unstable`の単純なトップレベル名を指定します。各パッケージは個別のnixpkgs Git SHAに固定します。

状態はコマンドを実行したディレクトリ単位です。`nixbrew.lock`にはパッケージ名とnixpkgs Git SHAをJSONで記録し、`.nixbrew/`にはローカルのGC rootを置きます。共有する状態ファイルは`nixbrew.lock`だけです。シェル設定は変更せず、システム全体にも適用しません。

`install`はすでに記録されているパッケージを更新しません。`sync`はlockに記録されたビルドを復元します。ビルドに失敗した項目はlockを変えず、既存revisionがあれば保持して、ほかの項目も処理した後に非ゼロで終了します。lock保存後のGC root削除に失敗した場合も非ゼロ終了になりますが、lockの変更は適用済みです。
