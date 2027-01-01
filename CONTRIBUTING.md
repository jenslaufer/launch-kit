# Contributing

Thanks for helping. Fork the repo, make your change on a branch, open a pull
request against `main`.

## Before you start

- Bugs and small fixes: open the PR directly.
- Features and larger changes: open an issue first and describe the problem
  you want to solve. That saves you work on something we would not merge.
- Security issues: never in public. See [SECURITY.md](SECURITY.md).
- Issue and PR numbers up to #533 in code comments and docs refer to the
  tracker from before the project went open source. They do not match the
  issues here.

## Set up

See the [Developer Guide](docs/development.md). Short version:

```bash
cp .env.example .env
echo "DEV_MODE=1" >> .env
echo "ADMIN_PASSWORD=$(openssl rand -base64 24)" >> .env   # admin@launch-kit.local
docker compose up --build
```

## Rules for a pull request

- **Tests first.** Every bug fix comes with a test that failed before the fix.
  Every feature comes with tests for the happy path and the edge cases.
- **Tenant isolation.** Every query that takes an ID from a request also
  filters by the tenant. Add a test that tenant B cannot read or change
  tenant A's object.
- **Small and focused.** One topic per PR. Explain *why* in the description.
- **Docs.** Update `backend/openapi.yaml` and `docs/` when an endpoint or its
  behaviour changes; update `.env.example` for a new variable.
- **Admin UI text** lives in `frontend/src/locales/de.json` and `en.json`;
  both files need the same keys.
- Code, comments and commit messages in English.

## Checks

Run these before you push:

```bash
(cd backend  && go vet ./... && go test ./... -count=1)
(cd frontend && npm ci && npm test)
node --test tools/*.test.mjs
```

E2E tests run against the built Docker images, see
[Developer Guide → Running Tests](docs/development.md#running-tests).

## License

By contributing you agree to two things:

1. Your contribution is licensed under the [GNU Affero General Public License v3.0](LICENSE) of
   this project.
2. You grant Solytics GmbH a perpetual, worldwide, non-exclusive, royalty-free and irrevocable
   right to use, modify and distribute your contribution under other license terms as well,
   including commercial licenses. Solytics offers the project under such a commercial license
   besides the AGPL, and can only do so if it holds these rights for every contribution.

You confirm that you wrote the contribution yourself or have the right to submit it on these terms.
