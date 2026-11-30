import { enUS as requestRedaction } from '../request-redaction'
import { enUS as experimental } from '../experimental'
import { enUS as autoModel } from '../auto-model'

export default {
  requestRedaction,
  ...experimental,
  autoModel,
  settings: {
    frontend: {
      title: 'Interface',
      description:
        'Choose the interface for this browser. Switching reloads the page and does not affect other visitors.',
      current: 'Current interface',
      previewNote:
        'Thumbnails are schematic. The new preview will be updated when its design is ready.',
      blocked: 'Save or discard your changes and wait for any ongoing operations before switching.',
      saveFailed: 'Unable to save your preference. Allow browser storage for this site and retry.',
      modern: {
        title: 'Modern',
        description: 'A modern management interface with sidebar navigation.',
      },
      classic: {
        title: 'Classic',
        description: 'The existing layout with full management features.',
      },
    },
    title: 'Settings',
    loading: 'Loading runtime settings…',
    loadFailed: 'Unable to load runtime settings.',
    stale: 'Runtime settings may be stale because the background refresh failed.',
    save: 'Save changes',
    saved: 'Settings saved.',
    savedAt: 'Settings saved at {time}.',
    saveFailed: 'Unable to update runtime settings. Your input is unchanged.',
    discard: 'Discard',
    dirtySummary: '{count} unsaved runtime settings',
    saveState: {
      saving: 'Saving settings',
      savingNote: 'Publishing all runtime settings…',
      baseline: 'Current published settings',
      baselineNote: 'No unsaved runtime-setting changes.',
    },
    discardConfirm: {
      title: 'Discard all unsaved changes?',
      description: 'All unsaved Settings edits will return to the current published baseline.',
      close: 'Close discard confirmation',
      cancel: 'Continue editing',
      confirm: 'Discard changes',
    },
    navigation: {
      label: 'Settings sections',
      caption: 'Sections',
      routing: 'Routing and scheduling',
      connection: 'Connection and timeouts',
      reliability: 'Retries and credential health',
      browserAccess: 'Headers and CORS',
      dataMaintenance: 'Data and maintenance',
      experimental: 'Experimental features',
      system: 'System information',
    },
    validation: {
      title: 'Fix these settings before saving:',
    },
    reliability: {
      title: 'Retries and credential health',
      description:
        'The retry policy on failure, plus how much slack a credential gets before being blacklisted and how often it is rechecked.',
    },
    runtime: {
      title: 'Connection and timeouts',
      description:
        'How connections reach upstream and the per-stage timeouts. Explicit values override built-in defaults; restoring a default uses the current version.',
      route_strategy: 'Route strategy',
      routeStrategies: {
        native_first: 'Native first',
        weighted_mix: 'Weighted mix',
      },
      routeStrategyHelp:
        'Native first favors native capabilities. Weighted mix lets native and converted candidates compete by effective weight; conversion may differ in capabilities. Request affinity still applies, so traffic shares are not guaranteed.',
      codex_live_mode: 'Live voice',
      liveModes: { off: 'Off', direct: 'Direct to upstream', relay: 'Gateway relay' },
      liveModeHelp:
        'Groups can override this default. Direct mode requires client access to upstream media. Relay mode requires a reachable media IP and UDP ports. Off disables voice only.',
      responses_websocket_enabled: 'Responses WebSocket',
      websocketHelp:
        'Groups can override this setting. Disabling closes affected WS connections and interrupts generation immediately; HTTP/SSE remains available.',
      first_byte_timeout: 'Native response / stream first-event timeout',
      request_timeout: 'Upstream request timeout per attempt',
      stream_idle_timeout: 'Stream idle timeout',
      retry_count: 'Extra retry count',
      retryCountHelp:
        'Maximum extra retries per request after the initial upstream attempt. The budget is shared across groups and does not reset when switching groups; 0 disables retries.',
      empty_response_retry: 'Empty response detection',
      emptyResponseRetryHelp:
        'Applies to streaming chat requests only. When upstream finishes normally without producing any content, the attempt counts as a failure and the next candidate is tried; the credential is neither cooled down nor blacklisted. Once retries are exhausted the upstream empty response is still delivered. Prewarm requests, continuation or conversation requests and WebSocket are exempt.',
      image_server_error_retry: 'Image 5xx retry',
      imageServerErrorRetryHelp:
        'Disabled by default; groups can override this setting. Applies to image generation and edit requests (/v1/images/generations and /v1/images/edits) only. When upstream returns an explicit HTTP 5xx response before anything is committed downstream, the current group is skipped and the next candidate is tried. Timeouts, disconnects, non-5xx errors, and committed streams are never retried. Image requests are not strictly idempotent and carry a small risk of duplicate upstream billing.',
      blacklist_threshold: 'Consecutive-failure blacklist threshold',
      blacklistThresholdHelp:
        'A credential is blacklisted after this many consecutive failures; 0 disables automatic blacklisting.',
      validation_interval: 'Credential validation interval',
      models_dev_auto_sync_enabled: 'Automatically sync the Models.dev catalog and prices',
      modelsDevAutoSyncHelp:
        'When enabled, the catalog and automatic prices sync on schedule. Manual sync remains available on Models.',
      environmentSource: 'Locked by environment',
      environmentManaged:
        'This setting is managed by an environment variable and cannot be changed here.',
      seconds: 'seconds',
      countUnit: 'times',
      timeoutError: 'Enter a positive safe integer no greater than 9,223,372,036.',
      nonNegativeIntegerError: 'Enter 0 or a positive whole number.',
      valueFor: 'Value for {field}',
      effectiveValue: '{value} seconds',
      effectiveCount: '{value} times',
      currentEffective: 'Current effective value',
      overrideValue: 'Explicit override value',
      defaultSource: 'Built-in default',
      overrideSource: 'Explicit override',
      pendingRestoreSource: 'Pending restore',
      override: 'Override',
      restoreDefault: 'Restore default',
      resetPending: 'Saving will restore the current version default',
      enabled: 'Enabled',
      disabled: 'Disabled',
    },
    affinity: {
      title: 'Routing and scheduling',
      description:
        'Decides which candidate is tried first, and whether a recently successful target is reused. Each Group can inherit or override this.',
      affinity_enabled: 'Enable request affinity',
      enabledHelp:
        'When disabled, only Groups that explicitly enable affinity can learn and reuse an affinity target.',
      affinity_ttl: 'Default lifetime',
      affinity_ttlEffective: '{value} seconds',
      affinity_ttlError: 'Enter a positive safe integer no greater than 9,223,372,036.',
      affinity_capacity: 'Cache capacity',
      affinity_capacityEffective: '{value} entries',
      affinity_capacityError: 'Enter a whole number between 1 and 1,000,000.',
      entries: 'entries',
    },
    headers: {
      description: 'Headers set, overridden, or removed before the request reaches upstream.',
      blockTitle: 'Upstream request header rules',
      ruleCount: '{count} rules',
    },
    browserAccess: {
      title: 'Headers and CORS',
      description:
        'CORS policy, plus header rewrite rules for requests sent upstream and responses returned to the browser. Applies only to the /v1 and /v1beta data plane; management APIs remain cross-origin restricted.',
      cors: {
        title: 'CORS policy',
        description: 'Allowed browser preflights return 204 before AccessKey authentication.',
        enabled: 'Enable CORS',
        enabledHelp: 'When disabled, existing OPTIONS and authentication behavior is preserved.',
        allowedOrigins: 'Allowed origins',
        allowedOriginsPlaceholder: 'app://obsidian.md, https://notes.example',
        allowedMethods: 'Allowed methods',
        allowedHeaders: 'Allowed request headers',
        exposedHeaders: 'Response headers exposed to browsers',
        maxAge: 'Preflight cache duration (seconds)',
        allowCredentials: 'Allow browser credentials',
        allowCredentialsHelp:
          'Used for cookies or client certificates; incompatible with origin *.',
        securityNotice:
          'Prefer an explicit origin allowlist. Origin * lets any web page call the data plane with an API key held by its visitor. Separate list values with commas.',
        enabledSummary: 'Enabled for {count} origins',
        disabledSummary: 'CORS is disabled; OPTIONS keeps its existing behavior.',
      },
      responseHeaders: {
        title: 'Downstream response header rules',
        description:
          'Set, override, or remove custom headers before every data-plane response is committed.',
        removeHint: 'Remove this Header from the downstream response.',
      },
      errors: {
        origins: 'Enter unique valid origins. * must be used alone and cannot allow credentials.',
        methods: 'Enter unique HTTP methods separated by commas.',
        headers: 'Enter unique Header names separated by commas. * must be used alone.',
        maxAge: 'Enter zero or a positive safe integer.',
      },
    },
    logs: {
      title: 'Data and maintenance',
      description: 'Scheduled cleanup and sync tasks that run in the background.',
      retention: 'Request-log retention days',
      effectiveValue: '{value} days',
      days: 'days',
      retentionError: 'Enter a whole number between 1 and 365.',
    },
    system: {
      title: 'System information',
      description: 'Read-only deployment and secret-source metadata with manual update checks.',
      loading: 'Loading system information…',
      loadFailed: 'Unable to load system information.',
      stale: 'System information may be stale because the background refresh failed.',
      version: 'Version',
      checkUpdate: 'Check for updates',
      checkingUpdate: 'Checking for updates…',
      latestVersion: 'You are already on the latest version',
      updateAvailable: 'Version {version} is available.',
      viewRelease: 'View release',
      checkUpdateFailed: 'Unable to check for updates. Please try again later.',
      deployment: 'Deployment',
      single: 'Single instance',
      databases: {
        sqlite: 'SQLite',
        mysql: 'MySQL',
        postgres: 'PostgreSQL',
      },
      singleBinary: 'Single binary',
      dataDir: 'Data directory',
      authKey: 'AUTH_KEY source',
      encryption: 'Encryption',
      enabled: 'Enabled',
      copyPath: 'Copy path',
      sources: {
        environment: 'Environment variable',
        key_file: 'Key file',
      },
      securityNote:
        'Only non-secret paths can be copied. AUTH_KEY and encryption-key contents are never shown.',
    },
  },
} as const
