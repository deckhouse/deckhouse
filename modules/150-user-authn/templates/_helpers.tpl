{{- define "is_basic_auth_enabled" }}
  {{- if .Values.userAuthn.internal.publishAPI.enabled }}
    {{- range $provider := .Values.userAuthn.internal.providers }}
      {{- if eq $provider.type "Crowd" }}
        {{- if $provider.crowd.enableBasicAuth }}
          not empty string
        {{- end }}
      {{- end }}
      {{- if eq $provider.type "OIDC" }}
        {{- if $provider.oidc.enableBasicAuth }}
          not empty string
        {{- end }}
      {{- end }}
      {{- if eq $provider.type "LDAP" }}
        {{- if $provider.ldap.enableBasicAuth }}
          not empty string
        {{- end }}
      {{- end }}
    {{- end }}
  {{- end }}
{{- end }}

{{- /* Returns "true" when Gateway API objects may be rendered: the module setting overrides */ -}}
{{- /* the global one, and an unset flag means enabled. Unlike helm_lib_module_gateway_enabled */ -}}
{{- /* it does not require a resolvable default Gateway — authenticator routes name their */ -}}
{{- /* ListenerSet explicitly in parentRefs and never fall back to the module gateway. */ -}}
{{- /* dig panics on a nil map, so missing module values, global.modules or gatewayAPI count as empty. */ -}}
{{- define "user_authn_gateway_api_enabled" -}}
  {{- $moduleValues := index .Values (include "helm_lib_module_camelcase_name" .) | default dict -}}
  {{- $globalModules := .Values.global.modules | default dict -}}
  {{- $global := dig "enabled" true (index $globalModules "gatewayAPI" | default dict) -}}
  {{- dig "enabled" $global (index $moduleValues "gatewayAPI" | default dict) -}}
{{- end -}}

{{- /* Returns "true" when a path prefix of an HTTPRoute may be the given path, by the rules of the */ -}}
{{- /* HTTPRoute CRD of the Gateway API: a path that starts with "/", of at most 1024 characters of */ -}}
{{- /* the allowed set or %XX escapes, without "//", "/./", "/../" or "%2F", not ending with "/." */ -}}
{{- /* or "/..". The API server refuses an HTTPRoute with another path, and that fails the release */ -}}
{{- /* of the module; hooks/dex_authenticator_sign_out.go has the same rules. */ -}}
{{- define "user_authn_http_route_takes_path" -}}
  {{- if and
        (hasPrefix "/" .)
        (le (len .) 1024)
        (regexMatch "^(?:[-A-Za-z0-9/._~!$&'()*+,;=:@]|%[0-9a-fA-F]{2})+$" .)
        (not (contains "//" .))
        (not (contains "/./" .))
        (not (contains "/../" .))
        (not (contains "%2f" (lower .)))
        (not (hasSuffix "/." .))
        (not (hasSuffix "/.." .)) -}}
    true
  {{- end -}}
{{- end -}}

{{- /* Seconds of a duration in the form the settings take: whole hours, minutes and seconds, in this */ -}}
{{- /* order ("30m", "2h30m", "24h"). */ -}}
{{- define "user_authn_duration_seconds" -}}
  {{- $seconds := 0 -}}
  {{- with regexFind "^[0-9]+h" . }}{{ $seconds = add $seconds (mul (trimSuffix "h" . | atoi) 3600) }}{{ end -}}
  {{- with regexFind "[0-9]+m" . }}{{ $seconds = add $seconds (mul (trimSuffix "m" . | atoi) 60) }}{{ end -}}
  {{- with regexFind "[0-9]+s$" . }}{{ $seconds = add $seconds (trimSuffix "s" . | atoi) }}{{ end -}}
  {{- $seconds -}}
{{- end -}}

{{- /* expiry.refreshTokens.validIfNotUsedFor of Dex: the setting, or 2190h capped by the absolute lifetime, so that a */ -}}
{{- /* refreshTokenAbsoluteLifetime shorter than 2190h set alone, valid before the setting appeared, stays valid. The */ -}}
{{- /* argument is userAuthn. */ -}}
{{- define "user_authn_refresh_token_valid_if_not_used_for" -}}
  {{- $absoluteLifetime := .refreshTokenAbsoluteLifetime | default "4380h" -}}
  {{- $validIfNotUsedFor := .refreshTokenValidIfNotUsedFor -}}
  {{- if not $validIfNotUsedFor -}}
    {{- $validIfNotUsedFor = "2190h" -}}
    {{- if gt (include "user_authn_duration_seconds" $validIfNotUsedFor | atoi) (include "user_authn_duration_seconds" $absoluteLifetime | atoi) -}}
      {{- $validIfNotUsedFor = $absoluteLifetime -}}
    {{- end -}}
  {{- end -}}
  {{- $validIfNotUsedFor -}}
{{- end -}}

{{- /* The second factors of each type of provider twoFactor covers, as JSON: {"LDAP": {"methods": ["WebAuthn"]}, */ -}}
{{- /* "Local": {"methods": ["TOTP", "WebAuthn"], "require": "All"}}. A type takes its providerTypeOverrides entry, */ -}}
{{- /* or methods and require. The Dex config and the user-authn controller read the same map. The argument is */ -}}
{{- /* userAuthn.twoFactor after the conversion of its version. */ -}}
{{- define "user_authn_two_factor_policy" -}}
  {{- $policy := dict -}}
  {{- $overrides := dict -}}
  {{- range $o := .providerTypeOverrides | default list -}}
    {{- $_ := set $overrides $o.providerType $o -}}
  {{- end -}}
  {{- range $type := .providerTypes | default (list "Local") -}}
    {{- $source := index $overrides $type | default $ -}}
    {{- $entry := dict "methods" ($source.methods | default (list "TOTP")) -}}
    {{- if $source.require }}{{ $_ := set $entry "require" $source.require }}{{ end -}}
    {{- $_ := set $policy $type $entry -}}
  {{- end -}}
  {{- $policy | toJson -}}
{{- end -}}
