# アプリ配布元と検証

`apps/catalog.json` の各項目は、特定のDMGをサイズ・ハッシュ・bundle識別情報で固定した配布定義です。NixMugはDMGのSHA-256をNix storeに固定し、配置前にbundle version/build、bundle ID、最低OS、実行ファイルのアーキテクチャ、コード署名の情報を照合します。カタログの記録は、開発元の署名が信頼できることまで保証するものではありません。

## Nani Translate

- 配布元: [公式のlatest-mac.yml](https://nani-desktop.kiok.jp/artifacts/latest-mac.yml)
- 対象: 1.1.18、`nani-1.1.18.dmg`、129,187,379 bytes
- DMG内のアプリ名: `Nani.app`
- manifestのSHA-512: `84d2f7f710288a62ff1e18903f83b462235d56e516b063a760c2daeb05b43e39c3b23e0ae4140e345e0a71e883bf9c059e4cb168d34aef71b00bfd51117bb110`
- 配布DMGのSHA-256: `e59237acd695ef1cb9774d3a0f6caa00037faca34e3e747d4ae1b4e2e03fced7`（取得済み実物の照合値）
- 実物bundle情報: `jp.kiok.nani`、version/build `1.1.18`、arm64、Info.plist最低OS `12.0`、Team ID `564X7RU5D4`
- 開発元が案内する最小macOSは14です。実物Info.plistの値12.0とは別の値として扱います。

manifestはDMGのファイル名・サイズ・SHA-512と、更新既定のZIPを示します。現行のmanifest自体にはSHA-256やbundle/署名情報がありません。DMG同一性とbundle情報は取得済みの実物から得た値です。今回DMGを再取得していません。

## Paco

- 配布元: [公式Sparkle appcast](https://paco-assets.kiok.jp/appcast.xml)
- 対象: 1.0.2/build 12、[Paco-1.0.2-12.dmg](https://paco-assets.kiok.jp/releases/Paco-1.0.2-12.dmg)、11,384,985 bytes、SHA-256 `d9822b3cde61cd4dcf9ff024f66eaee516241d90374def2ad858f30d18afe293`
- DMG内のアプリ名: `Paco.app`
- appcastのDMG署名: `+2OokDPWy1mvCIFwl3+Vh6bpn1ugLVDOM9VDGl1MfCeOD8utqK78fZJ61wDGROi8vMGbe0XhECaRZYqi0lU0Dg==`
- appcast記載: macOS 26.0以上、arm64
- 実物bundle情報: `jp.kiok.paco`、version/build `1.0.2`/`12`、最低OS `26.0`、Team ID `564X7RU5D4`
- 実物の署名済みInfo.plistにあるSparkle公開鍵 `gABUgWAiCcWXCCAkCLki6BLgiwdyDd6Xv+Y5jHySufI=` とappcastのedSignatureは取得したDMGに対してEd25519検証が成功しました。実物の `SUPublicEDKey` と `SURequireSignedFeed=true` も確認しました。NixMugはそのDMG署名を検証し、配置前にアプリ内の公開鍵が同じ値であることも確認します。
- Team IDが定義されたアプリは、`codesign --verify` でDeveloper ID Application証明書のApple信頼アンカー、bundle ID、証明書subject.OUのTeam IDをコード要件で検証します。この要件は外側の `.app` にだけ適用し、deep検証は内包コードの署名完全性を別途確認します。notarizationの合否はこの検証では確認しません。

DMGは一度だけ `/tmp` に取得し、サイズ・SHA-256・Sparkle Ed25519署名と、読み取り専用マウント内のbundle/署名情報を確認しました。アプリは起動していません。

## Kagamina Host

- 配布元: [公式GitHub Release v1.2.0](https://github.com/Twil3akine/Kagamina/releases/tag/v1.2.0)
- 対象: `KagaminaHost-v1.2.0-arm64.dmg`、2,113,860 bytes、Release APIのSHA-256 `9da0f58b538cdb04890401970f8ce4143410e6c311f1291b580d91bd75c0c4e6`
- DMG内のアプリ名: `KagaminaHost.app`
- bundle情報: `org.kagamina.host`、version/build `1.2.0`/`3`、arm64とx86_64、macOS 14.0以上
- 署名: ad hoc署名（Team IDなし）。ReleaseはDeveloper IDでnotarizeしていないと説明しています。公開SHA-256は取得物の同一性を照合しますが、開発元の署名や配布者の身元を証明しません。

Release本文・asset情報はGitHub APIで再確認しました。bundleと署名の値は前回の担当が取得済み実物で検証した結果に基づきます。今回、DMGは再取得していません。アプリ内更新の有無・方式、所有元の扱い、NixMugへの取り込み時期は未決です。カタログ登録はこれらの運用方針を決定しません。

## Kagamina Client

- 公式リポジトリの[project.yml](https://github.com/Twil3akine/Kagamina/blob/main/project.yml)にはmacOS `KagaminaClient` targetがあり、`MacClient` sourceを使います。[MacClient/Info.plist](https://github.com/Twil3akine/Kagamina/blob/main/MacClient/Info.plist)と[Config.xcconfig](https://github.com/Twil3akine/Kagamina/blob/main/Config.xcconfig)から、bundle ID設定値 `org.kagamina.client`、version/build `1.3.0`/`4`、最低OS 14.0を確認できます。これはソース内に別アプリのtargetがある根拠です。
- [公開Release一覧](https://api.github.com/repos/Twil3akine/Kagamina/releases)で確認できるv1.0.0〜v1.2.0の添付物はHost用DMGだけです。[公式README](https://github.com/Twil3akine/Kagamina/blob/main/README.md)の利用手順もmacOS HostのビルドとiOS ClientのXcode実行を案内し、MacClientの独立配布方法は記載していません。
- そのため、ClientのmacOS targetの存在は確認できますが、利用者向けの公式独立配布物や取得手段、取得物のハッシュ・署名・bundle内容は未確認です。独立した`.app`として配布・取得できる根拠が確認できるまで、NixMugのアプリ定義には追加しません。NixMugによる再配布も前提にしません。
