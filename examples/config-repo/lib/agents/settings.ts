import type { Doc } from "aqt-rig";

// Each agent's settings, from the app's published JSON schema: types only, so an editor suggests
// their keys and options. Shallow: the top-level keys and one level below them. They suggest and
// never refuse: an app reads more than its schema lists, so every key also takes any other value,
// and any other key passes.

/** Any JSON value. */
type Json = string | number | boolean | null | Json[] | { [key: string]: Json | undefined };

/** Any TOML value. */
type Toml = string | number | boolean | Toml[] | { [key: string]: Toml | undefined };

// What a key takes besides what it suggests. Text is added per key, and not where the key already
// takes any text: plain string beside named options would swallow them in the editor.
type OtherJson = number | boolean | null | Json[] | { [key: string]: Json | undefined };
type OtherToml = number | boolean | Toml[] | { [key: string]: Toml | undefined };

/** The keys and options of T as suggestions: each key also takes any other value. */
type Hints<T, Other> = { [K in keyof T]: T[K] | Other | ((string & {}) extends T[K] ? never : string) };

/** ~/.claude/settings.json, from https://json.schemastore.org/claude-code-settings.json. */
interface ClaudeSettings {
  apiKeyHelper?: string;
  autoMemoryEnabled?: boolean;
  autoUpdatesChannel?: "stable" | "latest" | (string & {});
  awsCredentialExport?: string;
  awsAuthRefresh?: string;
  claudeMdExcludes?: string[];
  cleanupPeriodDays?: number;
  env?: { [key: string]: string };
  attribution?: { commit?: string; pr?: string; sessionUrl?: boolean; [key: string]: Json | undefined };
  includeGitInstructions?: boolean;
  includeCoAuthoredBy?: boolean;
  plansDirectory?: string;
  respectGitignore?: boolean;
  permissions?: { allow?: string[]; deny?: string[]; ask?: string[]; defaultMode?: "acceptEdits" | "bypassPermissions" | "default" | "delegate" | "dontAsk" | "plan" | "auto" | "manual" | (string & {}); disableBypassPermissionsMode?: "disable" | (string & {}); disableAutoMode?: "disable" | (string & {}); blockWritesOutsideWorkingDirectories?: boolean; additionalDirectories?: string[]; [key: string]: Json | undefined };
  language?: string;
  model?: string;
  availableModels?: string[];
  modelOverrides?: { [key: string]: string };
  effortLevel?: "low" | "medium" | "high" | "xhigh" | (string & {});
  fastMode?: boolean;
  fastModePerSessionOptIn?: boolean;
  feedbackSurveyRate?: number;
  enableAllProjectMcpServers?: boolean;
  enabledMcpjsonServers?: string[];
  disabledMcpjsonServers?: string[];
  allowedMcpServers?: Json[];
  deniedMcpServers?: Json[];
  httpHookAllowedEnvVars?: string[];
  hooks?: { PreToolUse?: Json[]; PostToolUse?: Json[]; PostToolUseFailure?: Json[]; PermissionRequest?: Json[]; Notification?: Json[]; UserPromptSubmit?: Json[]; Stop?: Json[]; StopFailure?: Json[]; SubagentStart?: Json[]; SubagentStop?: Json[]; PreCompact?: Json[]; PostCompact?: Json[]; Elicitation?: Json[]; ElicitationResult?: Json[]; TeammateIdle?: Json[]; TaskCompleted?: Json[]; Setup?: Json[]; InstructionsLoaded?: Json[]; CwdChanged?: Json[]; FileChanged?: Json[]; ConfigChange?: Json[]; WorktreeCreate?: Json[]; WorktreeRemove?: Json[]; SessionStart?: Json[]; SessionEnd?: Json[]; PostToolBatch?: Json[]; TaskCreated?: Json[]; PermissionDenied?: Json[]; UserPromptExpansion?: Json[]; MessageDisplay?: Json[]; DirectoryAdded?: Json[]; [key: string]: Json | undefined };
  disableAllHooks?: boolean;
  allowedChannelPlugins?: ({ marketplace?: string; plugin?: string; [key: string]: Json | undefined })[];
  allowedHttpHookUrls?: string[];
  allowManagedHooksOnly?: boolean;
  allowManagedPermissionRulesOnly?: boolean;
  statusLine?: { type?: "command" | (string & {}); command?: string; padding?: number; refreshInterval?: number; hideVimModeIndicator?: boolean; [key: string]: Json | undefined };
  fileSuggestion?: { type?: "command" | (string & {}); command?: string; [key: string]: Json | undefined };
  enabledPlugins?: { [key: string]: Json };
  extraKnownMarketplaces?: { [key: string]: { source?: Json; installLocation?: string; autoUpdate?: boolean; lastUpdated?: string; [key: string]: Json | undefined } };
  strictKnownMarketplaces?: Json[];
  skippedMarketplaces?: string[];
  skippedPlugins?: string[];
  forceLoginMethod?: "claudeai" | "console" | "gateway" | (string & {});
  forceLoginOrgUUID?: string | string[];
  otelHeadersHelper?: string;
  outputStyle?: string;
  skipWebFetchPreflight?: boolean;
  sandbox?: { network?: Json; ignoreViolations?: { [key: string]: string[] }; excludedCommands?: string[]; autoAllowBashIfSandboxed?: boolean; enableWeakerNetworkIsolation?: boolean; enableWeakerNestedSandbox?: boolean; allowUnsandboxedCommands?: boolean; enabled?: boolean; filesystem?: Json; ripgrep?: Json; bwrapPath?: string; socatPath?: string; failIfUnavailable?: boolean; enabledPlatforms?: ("macos" | "linux" | "wsl" | "windows" | (string & {}))[]; credentials?: Json; allowAppleEvents?: boolean; [key: string]: Json | undefined };
  spinnerVerbs?: { mode?: "append" | "replace" | (string & {}); verbs?: string[]; [key: string]: Json | undefined };
  spinnerTipsEnabled?: boolean;
  spinnerTipsOverride?: { excludeDefault?: boolean; tips?: string[]; [key: string]: Json | undefined };
  terminalProgressBarEnabled?: boolean;
  showTurnDuration?: boolean;
  skillOverrides?: { [key: string]: "on" | "name-only" | "user-invocable-only" | "off" | (string & {}) };
  prefersReducedMotion?: boolean;
  prUrlTemplate?: string;
  alwaysThinkingEnabled?: boolean;
  companyAnnouncements?: string[];
  teammateMode?: "auto" | "in-process" | "tmux" | "iterm2" | (string & {});
  worktree?: { sparsePaths?: string[]; baseRef?: "fresh" | "head" | (string & {}); bgIsolation?: "worktree" | "none" | (string & {}); symlinkDirectories?: string[]; [key: string]: Json | undefined };
  parentSettingsBehavior?: "first-wins" | "merge" | (string & {});
  pluginTrustMessage?: string;
  pluginConfigs?: { [key: string]: { mcpServers?: { [key: string]: { [key: string]: string | number | boolean | string[] } }; options?: { [key: string]: string | number | boolean | string[] }; [key: string]: Json | undefined } };
  allowManagedMcpServersOnly?: boolean;
  blockedMarketplaces?: Json[];
  agent?: string;
  autoMemoryDirectory?: string;
  autoMode?: { allow?: string[]; soft_deny?: string[]; environment?: string[]; hard_deny?: string[]; classifyAllShell?: boolean; [key: string]: Json | undefined };
  channelsEnabled?: boolean;
  defaultShell?: "bash" | "powershell" | (string & {});
  disableDeepLinkRegistration?: "disable" | (string & {});
  disableSkillShellExecution?: boolean;
  forceRemoteSettingsRefresh?: boolean;
  minimumVersion?: string;
  showClearContextOnPlanAccept?: boolean;
  showThinkingSummaries?: boolean;
  skipDangerousModePermissionPrompt?: boolean;
  strictPluginOnlyCustomization?: boolean | ("skills" | "agents" | "hooks" | "mcp" | (string & {}))[];
  tui?: "fullscreen" | "default" | (string & {});
  viewMode?: "default" | "verbose" | "focus" | (string & {});
  useAutoModeDuringPlan?: boolean;
  voiceEnabled?: boolean;
  wslInheritsWindowsSettings?: boolean;
  subagentStatusLine?: { type?: "command" | (string & {}); command?: string; [key: string]: Json | undefined };
  advisorModel?: string;
  autoCompactEnabled?: boolean;
  disableAgentView?: boolean;
  editorMode?: "normal" | "vim" | (string & {});
  enforceAvailableModels?: boolean;
  fallbackModel?: string[];
  fileCheckpointingEnabled?: boolean;
  gcpAuthRefresh?: string;
  managedMcpServers?: Json[];
  skillListingMaxDescChars?: number;
  preferredNotifChannel?: "auto" | "terminal_bell" | "iterm2" | "iterm2_with_bell" | "kitty" | "ghostty" | "notifications_disabled" | (string & {});
  pluginSuggestionMarketplaces?: string[];
  requiredMaximumVersion?: string;
  requiredMinimumVersion?: string;
  respondToBashCommands?: boolean;
  skillListingBudgetFraction?: number;
  sshConfigs?: ({ id?: string; name?: string; sshHost?: string; sshPort?: number; sshIdentityFile?: string; startDirectory?: string; [key: string]: Json | undefined })[];
  sshHostAllowlist?: string[];
  theme?: "auto" | "dark" | "light" | "dark-daltonized" | "light-daltonized" | "dark-ansi" | "light-ansi" | (string & {});
  voice?: { enabled?: boolean; mode?: "hold" | "tap" | (string & {}); autoSubmit?: boolean; [key: string]: Json | undefined };
  wheelScrollAccelerationEnabled?: boolean;
  disableBundledSkills?: boolean;
  awaySummaryEnabled?: boolean;
  autoScrollEnabled?: boolean;
  allowAllClaudeAiMcps?: boolean;
  agentPushNotifEnabled?: boolean;
  axScreenReader?: boolean;
  claudeMd?: string;
  disableArtifact?: boolean;
  disableAutoMode?: "disable" | (string & {});
  disableClaudeAiConnectors?: boolean;
  disableRemoteControl?: boolean;
  disableWorkflows?: boolean;
  footerLinksRegexes?: ({ type?: "regex" | (string & {}); pattern?: string; url?: string; label?: string; [key: string]: Json | undefined })[];
  inputNeededNotifEnabled?: boolean;
  policyHelper?: { path?: string; timeoutMs?: number; refreshIntervalMs?: number; [key: string]: Json | undefined };
  remoteControlAtStartup?: boolean;
  syntaxHighlightingDisabled?: boolean;
  verbose?: boolean;
  workflowKeywordTriggerEnabled?: boolean;
  askUserQuestionTimeout?: "60s" | "5m" | "10m" | "never" | (string & {});
  teammateDefaultModel?: string | null;
  workflowSizeGuideline?: "unrestricted" | "small" | "medium" | "large" | (string & {});
  enableArtifact?: boolean;
  permissionExplainerEnabled?: boolean;
  diffTool?: "auto" | "terminal" | (string & {});
  externalEditorContext?: boolean;
  autoConnectIde?: boolean;
  autoInstallIdeExtension?: boolean;
  emojiCompletionEnabled?: boolean;
  vimInsertModeRemaps?: { [key: string]: string };
  processWrapper?: string;
  forceLoginGatewayUrl?: string;
  disableSideloadFlags?: boolean;
  browserExternalPageTools?: "disabled" | (string & {});
  disableBrowserExternalNavigation?: boolean;
  disableMobileSimulatorTools?: boolean;
  requireCoworkFullVmSandbox?: boolean;
  [key: string]: Json | undefined;
}

/** ~/.codex/config.toml, from https://developers.openai.com/codex/config-schema.json. */
interface CodexConfig {
  agents?: { default_subagent_model?: string; default_subagent_reasoning_effort?: string; enabled?: boolean; interrupt_message?: boolean; max_concurrent_threads_per_session?: number; max_depth?: number; [key: string]: Toml | undefined };
  allow_login_shell?: boolean;
  allow_symlinked_codex_home?: boolean;
  analytics?: { enabled?: boolean; [key: string]: Toml | undefined };
  approval_policy?: "on-request" | (string & {}) | { granular?: Toml; [key: string]: Toml | undefined } | "never" | (string & {});
  approvals_reviewer?: "user" | "auto_review" | "guardian_subagent" | (string & {});
  apps?: { _default?: Toml; [key: string]: Toml | undefined };
  apps_mcp_product_sku?: string;
  audio?: { microphone?: string; microphone_channel?: number | number[]; speaker?: string; [key: string]: Toml | undefined };
  auto_review?: { circuit_break_action?: "default" | "strict" | (string & {}); conversation_history_max_output_tokens?: number; experimental_conversation_history_prompt?: string; policy?: string; timeout_ms?: number; [key: string]: Toml | undefined };
  background_terminal_max_timeout?: number;
  browser_use?: { allow_history_access?: boolean; default_origin_policy?: Toml; origins?: { [key: string]: Toml }; [key: string]: Toml | undefined };
  chatgpt_base_url?: string;
  check_for_update_on_startup?: boolean;
  cli_auth_credentials_store?: "file" | "keyring" | "auto" | "ephemeral" | (string & {});
  cloud?: { skills?: Toml; [key: string]: Toml | undefined };
  code_mode?: { heartbeat_interval_s?: number; [key: string]: Toml | undefined };
  compact_prompt?: string;
  computer_use?: { default_app_access?: "allow" | "deny" | (string & {}); macos?: Toml; windows?: Toml; [key: string]: Toml | undefined };
  daybreak?: boolean;
  default_permissions?: string;
  desktop?: Toml;
  developer_instructions?: string;
  disable_paste_burst?: boolean;
  experimental_compact_prompt_file?: string;
  experimental_realtime_start_instructions?: string;
  experimental_realtime_webrtc_call_base_url?: string;
  experimental_realtime_ws_backend_prompt?: string;
  experimental_realtime_ws_base_url?: string;
  experimental_realtime_ws_model?: string;
  experimental_realtime_ws_startup_context?: string;
  experimental_thread_store?: { type?: "local" | (string & {}); [key: string]: Toml | undefined };
  experimental_use_unified_exec_tool?: boolean;
  features?: Toml;
  feedback?: { enabled?: boolean; [key: string]: Toml | undefined };
  file_opener?: "vscode" | "vscode-insiders" | "windsurf" | "cursor" | "none" | (string & {});
  forced_chatgpt_workspace_id?: string | string[];
  forced_login_method?: "chatgpt" | "api" | (string & {});
  ghost_snapshot?: { disable_warnings?: boolean; ignore_large_untracked_dirs?: number; ignore_large_untracked_files?: number; [key: string]: Toml | undefined };
  goals?: { max_goal_token_budget?: number; [key: string]: Toml | undefined };
  hide_agent_reasoning?: boolean;
  history?: { max_bytes?: number; persistence?: "save-all" | "none" | (string & {}); [key: string]: Toml | undefined };
  hooks?: { Interrupt?: Toml[]; PermissionRequest?: Toml[]; PostCompact?: Toml[]; PostModelRequest?: Toml[]; PostToolUse?: Toml[]; PreCompact?: Toml[]; PreModelRequest?: Toml[]; PreToolUse?: Toml[]; SessionEnd?: Toml[]; SessionStart?: Toml[]; Stop?: Toml[]; SubagentStart?: Toml[]; SubagentStop?: Toml[]; UserPromptSubmit?: Toml[]; state?: { [key: string]: Toml }; [key: string]: Toml | undefined };
  include_apps_instructions?: boolean;
  include_collaboration_mode_instructions?: boolean;
  include_environment_context?: boolean;
  include_environment_context_time?: boolean;
  include_permissions_instructions?: boolean;
  instructions?: string;
  log_dir?: string;
  marketplaces?: { [key: string]: { auto_update?: boolean; last_revision?: string; last_updated?: string; ref?: string; source?: string; source_type?: "git" | "local" | (string & {}); sparse_paths?: string[]; [key: string]: Toml | undefined } };
  mcp_enterprise_managed_auth?: { idp?: Toml; [key: string]: Toml | undefined };
  mcp_oauth_callback_port?: number;
  mcp_oauth_callback_url?: string;
  mcp_oauth_credentials_store?: "auto" | "file" | "keyring" | (string & {});
  mcp_optional_startup_grace_ms?: number;
  mcp_servers?: { [key: string]: { args?: string[]; auth?: "oauth" | "chatgpt" | "ema_auth" | (string & {}); bearer_token_env_var?: string; command?: string; cwd?: string; default_tools_approval_mode?: "auto" | "prompt" | "writes" | "approve" | (string & {}); disabled_tools?: string[]; enabled?: boolean; enabled_tools?: string[]; env?: { [key: string]: string }; env_http_headers?: { [key: string]: string }; env_vars?: Toml[]; environment_id?: string; http_headers?: { [key: string]: string }; http_headers_helper?: string; http_headers_helper_env_vars?: string[]; name?: string; oauth?: Toml; oauth_resource?: string; omit_tools_from?: ("code_mode" | "deferred" | "direct" | (string & {}))[]; required?: boolean; scopes?: string[]; startup_readiness?: "connection" | "catalog" | (string & {}); startup_timeout_ms?: number; startup_timeout_sec?: number; supports_parallel_tool_calls?: boolean; tool_input_schema_max_bytes?: number; tool_timeout_sec?: number; tools?: { [key: string]: Toml }; url?: string; [key: string]: Toml | undefined } };
  memories?: { consolidation_model?: string; consolidation_service_tier?: string; dedicated_tools?: boolean; disable_on_external_context?: boolean; dual_write?: boolean; extract_model?: string; generate_memories?: boolean; max_raw_memories_for_consolidation?: number; max_rollout_age_days?: number; max_rollouts_per_startup?: number; max_unused_days?: number; min_rate_limit_remaining_percent?: number; min_rollout_idle_hours?: number; use_memories?: boolean; version?: "v1" | "v2" | (string & {}); [key: string]: Toml | undefined };
  model?: string;
  model_auto_compact_token_limit?: number;
  model_auto_compact_token_limit_scope?: "total" | "body_after_prefix" | (string & {});
  model_catalog_json?: string;
  model_context_window?: number;
  model_instructions_file?: string;
  model_post_turn_compact_threshold_percent?: number;
  model_provider?: string;
  model_providers?: { [key: string]: { auth?: Toml; aws?: Toml; base_url?: string; capabilities?: Toml; credential_file?: string; env_http_headers?: { [key: string]: string }; env_key?: string; env_key_instructions?: string; experimental_bearer_token?: string; gateway_oauth?: Toml; http_headers?: { [key: string]: string }; location?: string; model_catalog_url?: string; name?: string; project_id?: string; query_params?: { [key: string]: string }; request_max_retries?: number; requires_openai_auth?: boolean; stream_idle_timeout_ms?: number; stream_max_retries?: number; supports_standalone_web_search?: boolean; supports_websockets?: boolean; websocket_connect_timeout_ms?: number; wire_api?: "responses" | (string & {}); [key: string]: Toml | undefined } };
  model_reasoning_effort?: string;
  model_reasoning_summary?: "auto" | "concise" | "detailed" | "none" | (string & {});
  model_verbosity?: "low" | "medium" | "high" | (string & {});
  notice?: { external_config_migration_prompts?: Toml; fast_default_opt_out?: boolean; hide_full_access_warning?: boolean; hide_gov_cloud_guidance?: boolean; "hide_gpt-5.1-codex-max_migration_prompt"?: boolean; hide_gpt5_1_migration_prompt?: boolean; hide_rate_limit_model_nudge?: boolean; hide_world_writable_warning?: boolean; model_migrations?: { [key: string]: string }; [key: string]: Toml | undefined };
  notify?: string[];
  openai_base_url?: string;
  orchestrator?: { mcp?: Toml; skills?: Toml; [key: string]: Toml | undefined };
  oss_provider?: string;
  otel?: { environment?: string; exporter?: Toml; headers_helper?: string; headers_helper_refresh_interval_ms?: number; log_agent_responses?: boolean; log_guardian_assessments?: boolean; log_sse_deltas?: boolean; log_user_prompt?: boolean; metrics_exporter?: Toml; span_attributes?: { [key: string]: string }; tool_result?: Toml; trace_exporter?: Toml; tracestate?: { [key: string]: { [key: string]: string } }; [key: string]: Toml | undefined };
  permissions?: Toml;
  personality?: "none" | "friendly" | "pragmatic" | (string & {});
  plan_mode_reasoning_effort?: string;
  plugins?: { _default?: Toml; [key: string]: Toml | undefined };
  profile?: string;
  profiles?: { [key: string]: { analytics?: Toml; approval_policy?: Toml; approvals_reviewer?: "user" | "auto_review" | "guardian_subagent" | (string & {}); chatgpt_base_url?: string; experimental_compact_prompt_file?: string; experimental_use_unified_exec_tool?: boolean; features?: Toml; include_apps_instructions?: boolean; include_collaboration_mode_instructions?: boolean; include_environment_context?: boolean; include_environment_context_time?: boolean; include_permissions_instructions?: boolean; model?: string; model_catalog_json?: string; model_instructions_file?: string; model_provider?: string; model_reasoning_effort?: string; model_reasoning_summary?: "auto" | "concise" | "detailed" | "none" | (string & {}); model_verbosity?: "low" | "medium" | "high" | (string & {}); oss_provider?: string; personality?: "none" | "friendly" | "pragmatic" | (string & {}); plan_mode_reasoning_effort?: string; sandbox_mode?: "read-only" | "workspace-write" | "danger-full-access" | (string & {}); service_tier?: string; tools?: Toml; tui?: Toml; web_search?: "disabled" | "cached" | "indexed" | "live" | (string & {}); windows?: Toml; [key: string]: Toml | undefined } };
  project_doc_fallback_filenames?: string[];
  project_doc_max_bytes?: number;
  project_root_markers?: string[];
  projects?: { [key: string]: { trust_level?: "trusted" | "untrusted" | (string & {}); [key: string]: Toml | undefined } };
  realtime?: { transport?: "webrtc" | "websocket" | (string & {}); type?: "conversational" | "transcription" | (string & {}); version?: "v1" | "v2" | "v3" | (string & {}); [key: string]: Toml | undefined };
  responses?: { process_mode?: "streaming" | "after_complete_response" | (string & {}); [key: string]: Toml | undefined };
  responses_api_metadata?: { [key: string]: string };
  review_model?: string;
  rollout_trace?: { max_bytes?: number; max_payload_bytes?: number; [key: string]: Toml | undefined };
  sandbox_mode?: "read-only" | "workspace-write" | "danger-full-access" | (string & {});
  sandbox_workspace_write?: { exclude_slash_tmp?: boolean; exclude_tmpdir_env_var?: boolean; network_access?: boolean; writable_roots?: string[]; [key: string]: Toml | undefined };
  service_tier?: string;
  shell_environment_policy?: { exclude?: string[]; experimental_use_profile?: boolean; filters?: { [key: string]: "include" | "exclude" | (string & {}) }; ignore_default_excludes?: boolean; include_only?: string[]; inherit?: "core" | "all" | "none" | (string & {}); set?: { [key: string]: string }; [key: string]: Toml | undefined };
  show_raw_agent_reasoning?: boolean;
  skills?: { bundled?: Toml; config?: Toml[]; include_instructions?: boolean; max_context_tokens?: number; [key: string]: Toml | undefined };
  sqlite_home?: string;
  suppress_unstable_features_warning?: boolean;
  thread_unload_delay_secs?: number;
  tool_output_token_limit?: number;
  tool_suggest?: { disabled_tools?: Toml[]; discoverables?: Toml[]; [key: string]: Toml | undefined };
  tools?: { experimental_request_user_input?: Toml; update_plan?: Toml; web_search?: Toml; [key: string]: Toml | undefined };
  tui?: { agents_overview_grouping?: "project" | "status" | "model" | (string & {}); alternate_screen?: "auto" | "always" | "never" | (string & {}); animations?: boolean; auto_recap?: boolean; collapse_turn_details?: boolean; copy_on_select?: "auto" | "always" | "never" | (string & {}); copy_on_select_clear_selection?: boolean; default_cloud_environments?: { [key: string]: { [key: string]: string } }; default_hosts?: { [key: string]: { [key: string]: string } }; disable_paste_burst?: boolean; effects?: Toml; fullscreen_transcript?: boolean; keymap?: Toml; model_availability_nux?: { [key: string]: number }; mouse_scroll_speed?: number; notification_condition?: "unfocused" | "always" | (string & {}); notification_method?: "auto" | "osc9" | "osc777" | "bel" | (string & {}); notifications?: boolean | string[]; pet?: string; pet_anchor?: "composer" | "screen-bottom" | (string & {}); presets?: { [key: string]: Toml }; question_esc_back?: boolean; raw_output_mode?: boolean; rendering?: Toml; resume_cwd?: "current" | "session" | (string & {}); right_click_paste?: "auto" | "on" | "off" | (string & {}); screen_reader_detection_done?: boolean; session_picker_view?: "comfortable" | "dense" | (string & {}); show_server_version_notice?: boolean; show_tooltips?: boolean; sidebar_width_percent?: number; status_line?: string[]; status_line_provider?: Toml; status_line_use_colors?: boolean; terminal_resize_reflow_max_rows?: number; terminal_title?: string[]; theme?: string; vim_mode_default?: boolean; [key: string]: Toml | undefined };
  web_search?: "disabled" | "cached" | "indexed" | "live" | (string & {});
  windows?: { allow_mxc?: boolean; sandbox?: "elevated" | "unelevated" | "mxc" | (string & {}); [key: string]: Toml | undefined };
  [key: string]: Toml | undefined;
}

/** Keys of ~/.claude/settings.json, as for.claude.settings takes them, any of them or all in local() or enforce(). */
export type ClaudeKeys = Doc<Hints<ClaudeSettings, OtherJson>>;

/** Keys of ~/.codex/config.toml, as for.codex.settings takes them, any of them or all in local() or enforce(). */
export type CodexKeys = Doc<Hints<CodexConfig, OtherToml>>;

type Known<T> = { [K in keyof T as string extends K ? never : number extends K ? never : K]: T[K] };

/** Check a Claude settings literal against the top-level keys and types this copy knows. */
export type KnownClaudeSettings = Doc<Known<ClaudeSettings>>;

/** Check a Codex settings literal against the top-level keys and types this copy knows. */
export type KnownCodexSettings = Doc<Known<CodexConfig>>;
