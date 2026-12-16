# 公式DMG配布定義

`catalog.json` には管理名と実際の `.app` ファイル名、公式HTTPS配布URL、DMGの厳密なサイズとSHA-256、bundle ID/version/build、対応アーキテクチャと最低OS、署名Team IDまたは明示的なad-hoc署名を記録します。公表SHA-512とSparkle Ed25519署名がある場合はそれも登録します。DMG内の `.app` 名とカタログの `bundle_name` は完全一致が必要です。

定義は、公式配布元と取得物を確認したものだけ追加してください。定義のない対象やサイズ・ハッシュ・bundle識別情報・署名が一致しない対象は、未検証の理由を表示し、検証済みとして扱いません。実在アプリの定義は個別調査後に追加します。

# 自己更新版の採用

Nani/Pacoは組み込みの公式feed経路を維持します。他の管理済みアプリでも、旧記録のNix固定DMGとGC rootを再検証でき、その中の署名済み.appに対応設定がある場合に `mug app adopt NAME` を実行できます。Sparkleは `SUFeedURL` と有効な `SUPublicEDKey` を必要とします。`SURequireSignedFeed` が省略された場合は既定値falseを使い、存在する場合は真偽値を要求します。trueなら署名済みfeedを必須にし、feed署名が提示された場合は設定にかかわらず検証します。DMGのEd25519署名は常に必須です。Electronは `Contents/Resources/app-update.yml` のgeneric HTTPS providerだけを受け付け、`latest-mac.yml` の単一DMGにあるSHA-512とサイズを検証します。両経路でHTTPS取得、Developer ID Team、版/build/アーキテクチャ、CDHashとbundle全体を照合し、同じ内容のNix固定DMGを復元用に記録します。更新後のbundleにある設定は、旧Nix固定版が認証した取得を検証する入力には使いません。非対応provider、署名方式、複数artifact、symlinkまたは不完全な設定は拒否します。外部.appの場合もadoptはその.appの内容や配置先を変更せず、restoreは再検証済みDMGのNix store pathを案内します。

設定形式の根拠は[SparkleのInfo.plist設定](https://sparkle-project.github.io/documentation/customization/)、[Sparkleのfeed署名と配布形式](https://sparkle-project.github.io/documentation/)、[electron-builderの自動更新](https://www.electron.build/docs/features/auto-update/)を参照してください。Electronの更新設定は平文としてアプリに含まれるため、秘密情報を含む設定は受け付けません（[electron-builderのpublish設定](https://www.electron.build/docs/publish/)）。
