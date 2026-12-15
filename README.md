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

## 動作

パッケージ名には、`nixpkgs-unstable`の単純なトップレベル名を指定します。各パッケージは個別のnixpkgs Git SHAに固定します。

状態はコマンドを実行したディレクトリ単位です。`nixbrew.lock`にはパッケージ名とnixpkgs Git SHAをJSONで記録し、`.nixbrew/`にはローカルのGC rootを置きます。共有する状態ファイルは`nixbrew.lock`だけです。シェル設定は変更せず、システム全体にも適用しません。

`install`はすでに記録されているパッケージを更新しません。`sync`はlockに記録されたビルドを復元します。ビルドに失敗した項目はlockを変えず、既存revisionがあれば保持して、ほかの項目も処理した後に非ゼロで終了します。lock保存後のGC root削除に失敗した場合も非ゼロ終了になりますが、lockの変更は適用済みです。
