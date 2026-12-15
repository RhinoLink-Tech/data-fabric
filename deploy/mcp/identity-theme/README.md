# Data Fabric identity theme

Chinese-first Keycloak login, registration and email pages for the WorkBuddy
identity stack. The light blue palette and split desktop layout follow the
Semovix product family while retaining the Data Fabric identity. The layout
collapses to a single column on small screens and adds no frontend framework,
external fonts or image requests.

The registration template renders the realm's configured user-profile fields,
terms and reCAPTCHA using Keycloak's base macros. It supports both username and
email-as-username realms. Styling the page does not require deleting profile
attributes or changing registration and verification policies.

## What is overridden

- Login and registration templates and the shared login stylesheet.
- Chinese messages for the most visible login and inherited base pages.
- The shared email layout and Chinese email messages.

Other pages, including password reset, required actions and errors, fall through
to Keycloak's base templates and use the shared stylesheet. Configured external
identity providers remain available on the login page.

## Deployment

1. Mount `deploy/mcp/identity-theme/data-fabric` read-only into the identity
   container at `/opt/keycloak/themes/data-fabric`.
2. In **Realm Settings → Themes**, select `data-fabric` for the login and
   email themes. The live container must be recreated with the mount before
   selecting the theme; changing files in a repository alone does not update
   an already-running container.
3. Verify registration, email verification, sign-in, password reset and any
   configured external providers in the target environment. Keep the existing
   realm profile, identity database and registration policies intact.

Keycloak caches themes by default. Follow the deployment's restart and cache
procedure when updating an existing mounted theme. Theme selection is a realm
setting; mounting files alone does not select it.

## Maintenance

- The templates target Keycloak 26.3.5. On a major upgrade, compare the
  registration template with the new base `register.ftl` and its macros.
- Email message placeholders `{0}`…`{n}` are part of Keycloak's contract and
  must remain unchanged.
- Keep form IDs `kc-form-login` and `kc-register-form`, the registration
  link, and the password reset link: the self-service acceptance script uses
  them to exercise the real flow.

## Local verification

From the repository root, run:

```bash
DF_IDENTITY_THEME_DIR="$PWD/deploy/mcp/identity-theme/data-fabric" \
  python3 scripts/test-workbuddy-self-service-identity.py
```

The acceptance test starts disposable containers with synthetic accounts and a
local email sink. It verifies the configured profile fields, registration and
email verification, password reset, OAuth, account switching, and MCP
isolation. It does not modify an existing Keycloak deployment.