Runwatch 1.1.0 adds [Google IAP single sign-on](https://github.com/Affanmir/Runwatch/blob/v1.1.0/docs/operations.md#google-iap-single-sign-on) for dashboards behind a global Google Cloud backend service. Basic authentication remains the default for existing installations.

- Enable IAP with a backend-specific audience. Dashboard access is read-only by default. Grant alert administration to specific email addresses.
- Expired sessions stop polling and offer a manual reload. Prometheus keeps a separate credential.
- Upgrade the chart and image together. Remove the dashboard password mount when enabling IAP.

- **Try it locally** with the [Docker Compose demo](https://github.com/Affanmir/Runwatch#try-it-locally).
- **Use a prebuilt image** by downloading the Linux archive for your platform and loading it with `docker load -i <archive.tar.gz>`. Check the release manifest for the registry reference and digest.
- **Install with Helm** using the chart archive and the [chart guide](https://github.com/Affanmir/Runwatch/tree/main/charts/runwatch). The chart defaults to disabled and requires an existing PostgreSQL database and secrets.
- **Check integrity** by downloading the packages and running `sha256sum -c SHA256SUMS` in the download directory.

The release includes functional checks for the application, persistence, container startup and chart rendering. These checks do not certify an image for use in a particular environment.
