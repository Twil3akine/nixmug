# アプリ配布元と検証

`apps/catalog.json` の各項目は、特定のDMGをサイズ・ハッシュ・bundle識別情報で固定した配布定義です。NixMugはDMGのSHA-256をNix storeに固定し、配置前にbundle version/build、bundle ID、最低OS、実行ファイルのアーキテクチャ、コード署名の情報を照合します。カタログの記録は、開発元の署名が信頼できることまで保証するものではありません。

## Nani Translate

- 配布元: [公式のlatest-mac.yml](https://nani-desktop.kiok.jp/artifacts/latest-mac.yml)
- 対象: 1.1.18、`nani-1.1.18.dmg`、129,187,379 bytes
- manifestのSHA-512: `84d2f7f710288a62ff1e18903f83b462235d56e516b063a760c2daeb05b43e39c3b23e0ae4140e345e0a71e883bf9c059e4cb168d34aef71b00bfd51117bb110`
- 配布DMGのSHA-256: `e59237acd695ef1cb9774d3a0f6caa00037faca34e3e747d4ae1b4e2e03fced7`（取得済み実物の照合値）
- 実物bundle情報: `jp.kiok.nani`、version/build `1.1.18`、arm64、Info.plist最低OS `12.0`、Team ID `564X7RU5D4`
- 開発元が案内する最小macOSは14です。実物Info.plistの値12.0とは別の値として扱います。

manifestはDMGのファイル名・サイズ・SHA-512と、更新既定のZIPを示します。現行のmanifest自体にはSHA-256やbundle/署名情報がありません。DMG同一性とbundle情報は取得済みの実物から得た値です。今回DMGを再取得していません。
