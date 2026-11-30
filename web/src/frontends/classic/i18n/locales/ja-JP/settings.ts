import { jaJP as requestRedaction } from '../request-redaction'
import { jaJP as experimental } from '../experimental'
import { jaJP as autoModel } from '../auto-model'

export default {
  requestRedaction,
  ...experimental,
  autoModel,
  settings: {
    frontend: {
      title: '画面設定',
      description:
        'このブラウザで使用する画面を選択します。切り替えると再読み込みされます。他の利用者には影響しません。',
      current: '現在の画面',
      previewNote: 'サムネイルは概略図です。新版のプレビューはデザイン確定後に更新されます。',
      blocked: '変更を保存または破棄し、進行中の操作が完了してから切り替えてください。',
      saveFailed: '設定を保存できません。このサイトのブラウザストレージを許可してください。',
      modern: { title: 'モダン版', description: 'サイドバーで操作するモダンな管理画面。' },
      classic: { title: 'クラシック版', description: '従来のレイアウトとすべての管理機能。' },
    },
    title: '設定',
    loading: '実行設定を読み込み中…',
    loadFailed: '実行設定を読み込めません。',
    stale: 'バックグラウンド更新に失敗したため、実行設定が古い可能性があります。',
    save: '変更を保存',
    saved: '設定を保存しました。',
    savedAt: '{time} に設定を保存しました。',
    saveFailed: '実行設定を更新できません。入力内容は保持されています。',
    discard: '変更を破棄',
    dirtySummary: '未保存の実行設定が {count} 件あります',
    saveState: {
      saving: '設定を保存中',
      savingNote: 'すべての実行設定を公開中です…',
      baseline: '現在公開中の設定',
      baselineNote: '未保存の実行設定の変更はありません。',
    },
    discardConfirm: {
      title: '未保存の変更をすべて破棄しますか？',
      description: '未保存の設定編集はすべて現在公開中のベースラインに戻ります。',
      close: '破棄確認を閉じる',
      cancel: '編集を続ける',
      confirm: '変更を破棄',
    },
    navigation: {
      label: '設定セクション',
      caption: 'セクション',
      routing: 'ルーティングとスケジューリング',
      connection: '接続とタイムアウト',
      reliability: '再試行と認証情報の健全性',
      browserAccess: 'Header とクロスオリジン',
      dataMaintenance: 'データとメンテナンス',
      experimental: '実験的機能',
      system: 'システム情報',
    },
    validation: {
      title: '保存前に次の設定を修正してください:',
    },
    reliability: {
      title: '再試行と認証情報の健全性',
      description:
        '失敗時の再試行方針と、認証情報がブラックリスト登録されるまでの許容度、再検証の間隔です。',
    },
    runtime: {
      title: '接続とタイムアウト',
      description:
        'アップストリームへの接続方法と各段階のタイムアウトです。明示値は組み込み既定値を上書きし、既定値の復元後は現在のバージョンが有効値を決めます。',
      route_strategy: 'ルート戦略',
      routeStrategies: {
        native_first: 'ネイティブ優先',
        weighted_mix: '混合ウェイト',
      },
      routeStrategyHelp:
        'ネイティブ優先は本来の機能をできるだけ維持します。混合ウェイトではネイティブと変換候補が有効ウェイトで競合し、変換による機能差が生じる場合があります。リクエスト親和性は引き続き有効で、厳密なトラフィック比率は保証されません。',
      codex_live_mode: 'リアルタイム音声',
      liveModes: { off: '無効', direct: '上流に直接接続', relay: 'ゲートウェイ中継' },
      liveModeHelp:
        'グループで既定値を上書きできます。直接接続はクライアントから上流への通信が必要です。中継には到達可能なメディア IP と UDP ポートが必要です。無効にしてもテキストは利用できます。',
      responses_websocket_enabled: 'Responses WebSocket',
      websocketHelp:
        'グループで上書きできます。無効化すると対象の WS 接続と生成を直ちに終了します。HTTP/SSE は影響を受けません。',
      first_byte_timeout: 'ネイティブ応答 / ストリーム初回イベントのタイムアウト',
      request_timeout: '上流リクエスト1回あたりのタイムアウト',
      stream_idle_timeout: 'ストリームアイドルタイムアウト',
      retry_count: '追加再試行回数',
      retryCountHelp:
        'リクエストごとに、最初の上流試行後に追加できる再試行の上限です。グループ間で共有し、切り替えてもリセットしません。0 で再試行を無効化します。',
      empty_response_retry: '空応答の検出',
      emptyResponseRetryHelp:
        'ストリーミングの対話リクエストにのみ適用します。上流が正常に完了しても内容を一切生成しなかった場合は失敗として次の候補で再試行します。認証情報のクールダウンやブラックリスト登録は行いません。再試行を使い切った場合でも、上流が返した空の応答をそのままクライアントへ渡します。プリウォームリクエスト、会話の継続リクエスト、WebSocket は対象外です。',
      image_server_error_retry: '画像 5xx リトライ',
      imageServerErrorRetryHelp:
        '既定では無効で、グループ単位で上書きできます。画像生成・編集リクエスト（/v1/images/generations および /v1/images/edits）にのみ適用します。下流へ応答を確定する前に上流から明示的な HTTP 5xx を受け取った場合、現在のグループをスキップして次の候補で再試行します。タイムアウト、切断、5xx 以外のエラー、確定済みストリームは再試行しません。画像リクエストは厳密な冪等性を持たず、わずかな重複課金リスクがあります。',
      blacklist_threshold: '連続失敗のブラックリストしきい値',
      blacklistThresholdHelp:
        'この連続失敗回数に達すると認証情報をブラックリストへ登録します。0 で自動登録を無効化します。',
      validation_interval: '認証情報の検証間隔',
      models_dev_auto_sync_enabled: 'Models.dev カタログと価格を自動同期',
      modelsDevAutoSyncHelp:
        '有効にするとカタログと自動価格を定期同期します。Models 画面からの手動同期は引き続き利用できます。',
      environmentSource: '環境変数で固定',
      environmentManaged: 'この設定は環境変数で管理されているため、ここでは変更できません。',
      seconds: '秒',
      countUnit: '回',
      timeoutError: '9,223,372,036 以下の正の安全な整数を入力してください。',
      nonNegativeIntegerError: '0 または正の整数を入力してください。',
      valueFor: '{field} の値',
      effectiveValue: '{value} 秒',
      effectiveCount: '{value} 回',
      currentEffective: '現在の有効値',
      overrideValue: '明示的な上書き値',
      defaultSource: '組み込み既定値',
      overrideSource: '明示的な上書き',
      pendingRestoreSource: '復元待ち',
      override: '上書き',
      restoreDefault: '既定値に戻す',
      resetPending: '保存すると現在のバージョンの既定値に戻ります',
      enabled: '有効',
      disabled: '無効',
    },
    affinity: {
      title: 'ルーティングとスケジューリング',
      description:
        'どの候補を先に試すか、直近成功したターゲットを再利用するかを決めます。グループごとに継承または上書きできます。',
      affinity_enabled: 'リクエストアフィニティを有効化',
      enabledHelp:
        '無効の場合、明示的に有効化したグループのみアフィニティ対象を学習して再利用できます。',
      affinity_ttl: '既定の有効期間',
      affinity_ttlEffective: '{value} 秒',
      affinity_ttlError: '9,223,372,036 以下の正の安全な整数を入力してください。',
      affinity_capacity: 'キャッシュ容量',
      affinity_capacityEffective: '{value} 件',
      affinity_capacityError: '1 から 1,000,000 までの整数を入力してください。',
      entries: '件',
    },
    headers: {
      description: 'アップストリームへ送る前に設定・上書き・削除するリクエストヘッダーです。',
      blockTitle: 'アップストリームリクエストヘッダールール',
      ruleCount: '{count} 件のルール',
    },
    browserAccess: {
      title: 'Header とクロスオリジン',
      description:
        'クロスオリジンアクセスポリシーと、アップストリームへの送信時およびブラウザーへの返却時の Header 書き換えルールです。/v1 と /v1beta のデータプレーンだけに適用し、管理 API はクロスオリジンで公開しません。',
      cors: {
        title: 'CORS ポリシー',
        description: '許可されたプリフライトは AccessKey 認証前に 204 を返します。',
        enabled: 'CORS を有効化',
        enabledHelp: '無効時は既存の OPTIONS と認証動作を維持します。',
        allowedOrigins: '許可するオリジン',
        allowedOriginsPlaceholder: 'app://obsidian.md, https://notes.example',
        allowedMethods: '許可するメソッド',
        allowedHeaders: '許可するリクエストヘッダー',
        exposedHeaders: 'ブラウザーに公開するレスポンスヘッダー',
        maxAge: 'プリフライトキャッシュ時間（秒）',
        allowCredentials: 'ブラウザー資格情報を許可',
        allowCredentialsHelp:
          'Cookie またはクライアント証明書用です。オリジン * とは併用できません。',
        securityNotice:
          '明示的なオリジン許可リストを推奨します。オリジン * は、訪問者が保持する API Key を使って任意の Web ページからデータプレーンを呼び出せるようにします。リストはカンマで区切ります。',
        enabledSummary: '{count} 個のオリジンに対して有効',
        disabledSummary: 'CORS は無効です。OPTIONS は既存の動作を維持します。',
      },
      responseHeaders: {
        title: 'ダウンストリームレスポンスヘッダールール',
        description:
          'すべてのデータプレーンレスポンスを確定する前にカスタムヘッダーを設定、上書き、または削除します。',
        removeHint: 'ダウンストリームレスポンスからこの Header を削除します。',
      },
      errors: {
        origins:
          '一意で有効なオリジンを入力してください。* は単独で使用し、資格情報を許可できません。',
        methods: '一意の HTTP メソッドをカンマ区切りで入力してください。',
        headers: '一意の Header 名をカンマ区切りで入力してください。* は単独で使用します。',
        maxAge: '0 または正の安全な整数を入力してください。',
      },
    },
    logs: {
      title: 'データとメンテナンス',
      description: 'バックグラウンドで実行される定期的なクリーンアップと同期タスクです。',
      retention: 'リクエストログ保持日数',
      effectiveValue: '{value} 日',
      days: '日',
      retentionError: '1 から 365 までの整数を入力してください。',
    },
    system: {
      title: 'システム情報',
      description: 'デプロイとシークレット取得元を表示し、手動で更新を確認できます。',
      loading: 'システム情報を読み込み中…',
      loadFailed: 'システム情報を読み込めません。',
      stale: 'バックグラウンド更新に失敗したため、システム情報が古い可能性があります。',
      version: 'バージョン',
      checkUpdate: '更新を確認',
      checkingUpdate: '更新を確認中…',
      latestVersion: '現在のバージョンは最新です',
      updateAvailable: '新しいバージョン {version} があります。',
      viewRelease: 'リリースを表示',
      checkUpdateFailed: '更新を確認できません。後でもう一度お試しください。',
      deployment: 'デプロイ',
      single: '単一インスタンス',
      databases: {
        sqlite: 'SQLite',
        mysql: 'MySQL',
        postgres: 'PostgreSQL',
      },
      singleBinary: '単一バイナリ',
      dataDir: 'データディレクトリ',
      authKey: 'AUTH_KEY の取得元',
      encryption: '暗号化',
      enabled: '有効',
      copyPath: 'パスをコピー',
      sources: {
        environment: '環境変数',
        key_file: 'キーファイル',
      },
      securityNote:
        'コピーできるのは機密でないパスだけです。AUTH_KEY や暗号化キーの内容は表示しません。',
    },
  },
} as const
