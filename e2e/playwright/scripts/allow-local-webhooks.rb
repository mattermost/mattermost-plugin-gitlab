# frozen_string_literal: true

# Re-apply the local webhook setting after Sidekiq restarts.
# Keep this in step with ensure_local_webhooks in bootstrap-gitlab.rb.
# This script must not create users or tokens.

settings = ApplicationSetting.current
settings.allow_local_requests_from_web_hooks_and_services = true
if settings.respond_to?(:dns_rebinding_protection_enabled=)
    settings.dns_rebinding_protection_enabled = false
end
settings.save!
if settings.class.respond_to?(:expire)
    settings.class.expire
end
if defined?(Gitlab::CurrentSettings) && Gitlab::CurrentSettings.respond_to?(:expire_current_application_settings)
    Gitlab::CurrentSettings.expire_current_application_settings
end
