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

## 明示的な自己更新の採用

`mug app sync [NAME]` は、起動中コード、ディスク上のアプリ、Nixから復元できる記録版を表示します。記録と現物が一致する場合は成功し、何も変更しません。差分・署名不一致・状態不明がある場合も現物を置き換えず、理由と次の操作を表示します。Nani/Pacoは従来どおり組み込みの公式feedから検証します。他の管理済みアプリは、記録済みNix固定DMGを再検証でき、その中の署名済みアプリからSparkleまたはElectron generic HTTPSの更新設定を安全に読める場合に限り、`mug app adopt NAME` で採用できます。対応する設定がない、形式が未対応、または起動中コードの場所や状態を確認できない場合は採用しません。トップレベルの `mug sync` は最初に「管理アプリ状態（読み取り専用）」、続けて「Nix CLI package sync」を表示し、Nix CLIの同期ではアプリbundleを置き換えません。

`mug app restore NAME` は記録版と現物が一致しているかを再確認するだけです。未採用の自己更新版など差分のあるbundleを戻すときは、対応する更新設定を持つ管理済みアプリなら先に `mug app adopt NAME` で取得元と実体を検証し、その後 `mug app restore NAME --previous` を実行します。外部.appは読み取り専用です。`adopt` はそのパスのアプリを変更せず復元用DMGの記録を更新し、外部配置の `restore` は再検証したDMGのstore pathを案内するだけで外部.appを書き換えません。復元先の版、現在の版、アプリデータを変更しないことを表示し、利用者が `yes` と入力した場合だけ管理配置を切り替えます。プロセス起動中、状態不明、リンク、署名・内容不一致、Nix固定入力の不一致、volume swap非対応では中止します。アプリbundle以外のユーザーデータやパスは読み書きせず、bundleのswapだけを行います。現在版と前回版のNix DMGを再検証し、前回版へ切り替えた後は切り替え前の版を`previous`として保持します。

直接指定は `mug app install ./Example.dmg` または `mug app install https://example.com/Example.dmg` で行います。入力はprivate一時領域へコピー/取得してサイズ・SHA-256を確定し、読み取り専用mountで単一.app、Apple Silicon対応、Developer ID署名とTeam ID、bundle ID・version/build、完全なbundle digestとsymlinkを照合します。HTTPSは組込みpublic HTTPS clientを通し、queryを含むURL、userinfo、fragment、非public host、無効なredirectを拒否します。URLのhashはHomebrew等の署名済カタログが裏付けない限り、公式のhashとして表示しません。確認画面には署名済みDeveloper ID `Authority`とTeam IDを表示します。

検証後、利用者の確認前に取得元、管理名、実際の.app名、署名主体、bundle identity、DMG hash/size、Nix固定DMGと配置先を表示します。`yes` がなければ記録・Nix root・配置先を作りません。記録の `source_kind` は `direct-local` または `direct-https` です。ローカル入力の `source_url` はURL escapeした `file://` originで、Nix storeに固定したDMGから再構築するため元ファイルは不要です。HTTPS直接入力は元URLとhashを記録し、再取得時も同じURLのDMG hash、署名、bundle内容が記録に一致しなければ固定しません。Homebrew Cask tokenや公式配布元としては扱いません。

復元では、アプリ配置先と同じvolumeに新bundleをstageし、`RENAME_SWAP`で配置版とstage版を交換します。Nix管理記録の保存に失敗した場合は、両bundleのCDHashと内容digestを再照合してから逆交換します。逆交換や中断復旧の状態を確認できない場合は、bundleと`restore-NAME.json` journalを残してapp変更を止め、手動復旧を案内します。既存bundleを削除・強行置換せず、未完了journalの自動cleanupや自動復帰はしません。

`mug app adopt NAME` は既存の管理記録があるアプリに対する明示操作です。Nani TranslateとPacoは組み込みの公式feed経路を使います。他の名前では、管理記録のNix固定DMG、GC root、bundle署名と内容を再検証した後、固定DMG内の署名済み.appから更新設定を読みます。更新後のディスク.appにあるURLや鍵を、その更新DMGの取得・検証には使いません。外部配置の.appも対象にできますが、配置先は変更しません。対応設定がない、feed URLが公開HTTPSでない、取得形式・署名が未対応、候補が一意でない場合は拒否します。現時点でKagamina Hostには対応する検証済み更新経路がないため採用できません。

採用処理は、Nani/Pacoでは組み込みの公式feedを取得し、他の対応アプリではNix固定DMGに記録されたSparkleまたはElectron generic HTTPSのURLからfeedを取得します。ディスク上の `.app` と候補DMG内の `.app` はbundle ID・version・build・最低OS・Developer ID Team・arm64を確認し、CDHashとbundle全体digestも一致させます。起動中アプリの情報はディスク版の判定に使いません。起動中コードが別のパスにある、または起動状態を確認できない場合は中止します。起動中コードはそのまま動き続けます。

feedからDMG候補を一意に選びます。Sparkleは記録済み旧版の `SUPublicEDKey` で署名を検証します。`SURequireSignedFeed` が未指定なら既定値falseとして扱い、存在する場合は真偽値であることを確認します。trueなら署名済みfeedを必須にし、設定にかかわらず署名が提示されたfeedは検証します。候補DMGのEd25519署名は常に必須です。Electronはgeneric HTTPS providerに限り、`latest-mac.yml` の単一DMG項目に記録されたサイズとSHA-512を照合します。Electronの署名manifestなど未対応形式は拒否します。Nani/Pacoの従来feedでは、Pacoのfeed全体と候補DMGの署名を組み込み公開鍵で検証し、Naniでは対象versionのDMG項目からサイズとSHA-512を取得します。全経路で実物からSHA-256を計算し、bundle識別子、版/build、署名、アーキテクチャを確認します。DMG内アプリとディスク版アプリについて、相対パス、ファイル種別・mode、通常ファイルの全byte、symlinkの相対リンク先から内容digestを計算して一致を必須にします。

検証済みDMGのURL、サイズ、SHA-256/SHA-512、利用可能な署名値、bundle ID/version/build、署名Team IDまたはad hoc区分、対応アーキテクチャ、CDHash、bundle内容digestを管理記録に保存し、Nixの固定SHA-256入力としてGC rootを設定します。記録が更新された後も、その時点のDMGと署名情報から復元できます。直前に記録された復元版を1世代保持し、さらに古いrootは新記録の保存後に整理します。検証・固定・記録保存のどこかで失敗した場合は採用を中止し、旧記録と旧rootを保持します。アプリ本体の置換、起動、アプリデータの変更はしません。

同じversion/buildでもbundle内容が一致しない候補は拒否します。すでにディスク版と記録済みDMGのbundle内容が一致する場合は成功扱いで、管理記録やrootは変更しません。
