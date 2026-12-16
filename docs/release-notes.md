Runwatch monitors GitHub Actions queues, job execution, workflow timing and failures. It includes a React dashboard, PostgreSQL history, dashboard alerts and optional webhook delivery.

- **Try it locally** with the [Docker Compose demo](https://github.com/Affanmir/Runwatch#try-it-locally).
- **Use a prebuilt image** by downloading the Linux archive for your platform and loading it with `docker load -i <archive.tar.gz>`. Check the release manifest for the registry reference and digest.
- **Install with Helm** using the chart archive and the [chart guide](https://github.com/Affanmir/Runwatch/tree/main/charts/runwatch). The chart defaults to disabled and requires an existing PostgreSQL database and secrets.
- **Check integrity** by downloading the packages and running `sha256sum -c SHA256SUMS` in the download directory.

The release includes functional checks for the application, persistence, container startup and chart rendering. These checks do not certify an image for use in a particular environment.
