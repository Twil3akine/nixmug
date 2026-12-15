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

## Paco

- 配布元: [公式Sparkle appcast](https://paco-assets.kiok.jp/appcast.xml)
- 対象: 1.0.2/build 12、[Paco-1.0.2-12.dmg](https://paco-assets.kiok.jp/releases/Paco-1.0.2-12.dmg)、11,384,985 bytes、SHA-256 `d9822b3cde61cd4dcf9ff024f66eaee516241d90374def2ad858f30d18afe293`
- appcastのDMG署名: `+2OokDPWy1mvCIFwl3+Vh6bpn1ugLVDOM9VDGl1MfCeOD8utqK78fZJ61wDGROi8vMGbe0XhECaRZYqi0lU0Dg==`
- appcast記載: macOS 26.0以上、arm64
- 実物bundle情報: `jp.kiok.paco`、version/build `1.0.2`/`12`、最低OS `26.0`、Team ID `564X7RU5D4`
- 実物の署名済みInfo.plistにあるSparkle公開鍵 `gABUgWAiCcWXCCAkCLki6BLgiwdyDd6Xv+Y5jHySufI=` とappcastのedSignatureは取得したDMGに対してEd25519検証が成功しました。実物の `SUPublicEDKey` と `SURequireSignedFeed=true` も確認しました。NixMugはそのDMG署名を検証し、配置前にアプリ内の公開鍵が同じ値であることも確認します。
- `codesign --verify --deep --strict` とTeam IDを確認しました。これはDeveloper ID署名の信頼判定やnotarizationの確認を意味しません。

DMGは一度だけ `/tmp` に取得し、サイズ・SHA-256・Sparkle Ed25519署名と、読み取り専用マウント内のbundle/署名情報を確認しました。アプリは起動していません。

## Kagamina Host

調査は#19で追記します。
