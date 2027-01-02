# CWCloud CE RESTful API

This is the RESTful API of the **CWCloud Community Edition (CE)**. It also exists in Enterprise Edition (EE).

You'll find more documentation on https://www.cwcloud.tech, for both editions: each page is tagged [CE](https://www.cwcloud.tech/docs/tags/ce) and/or [EE](https://www.cwcloud.tech/docs/tags/ee).

## Git mirrors

* Main mirror: https://gitness.cwcloud.tech/oss/cwcloud/cwcloud-api.git
* Github mirror: https://github.com/cwcloudtech/cwcloud-api.git
* Gitlab mirror: https://gitlab.com/cwcloudtech/cwcloud-api.git

## Stack

The API, the FaaS consumer and the scheduler are written in Go ([chi](https://github.com/go-chi/chi)):

| Directory | Content |
| --- | --- |
| `cmd/` | the `api`, `consumer` and `scheduler` programs, and `jinjanate` which renders the jinja2 templates of the environments |
| `internal/api/` | the routes and handlers, by domain |
| `internal/openapi/openapi.json` | the contract: it validates the requests, gives the default values and is served on `/` |
| `internal/drivers/` | the cloud providers (Pulumi), behind the `Driver` interface |
| `internal/adapters/` | the caches, pubsubs and emails: to add one, implement the interface of the package and register it |
| `internal/jinja/` | the jinja2 engine, for the templates stored in the database |
| `runtime/` | what the functions need: `utils.py`, always imported by the python ones, and the scripts running each language |
| `src/migrations/` | the Flyway migrations |

The python functions can import the standard library, `requests` and `PyYAML` (see `runtime/python/requirements.txt`).

## The cloud providers

| Provider | Driver | Instances | Buckets | Registries | DNS |
| --- | --- | --- | --- | --- | --- |
| Scaleway | `ScalewayDriver` | yes | yes | yes | yes |
| OVHcloud | `OvhDriver` | yes | yes | yes | yes |
| AWS | `AwsDriver` | yes | yes | yes | yes |
| GCP | `GcpDriver` | yes | yes | yes | yes |
| Azure | `AzureDriver` | yes | yes | yes | yes |
| Alibaba Cloud | `AlibabaDriver` | yes | yes | yes | yes |
| IONOS | `IonosDriver` | yes | yes | yes | yes |
| Exoscale | `ExoscaleDriver` | yes | yes | no | yes |
| Clever Cloud | `CleverCloudDriver` | no | yes | no | no |
| Proxmox VE | `ProxmoxDriver` | yes | no | no | no |
| Cloudflare | `CloudflareDriver` | no | no | no | yes |

The creation of an instance, of a bucket or of a registry on a provider without them answers a 405 (`instance_not_supported`, `bucket_not_supported`, `registry_not_supported`).

Clever Cloud is called directly, without Pulumi, with an API token (`CLEVERCLOUD_API_TOKEN`). The keys of Cellar belong to an add-on, and open all of its buckets: each bucket has an add-on of its own, named after it. Deleting the bucket deletes the add-on too, unless it has other buckets. A bucket which still has objects isn't deleted.

The credentials of a registry are the ones of `docker login`, limited to it: `GET /v1/registry/{provider}/{region}/{id}/docker-login` gives them with the server and an example of image. They are permanent, but those of AWS: ECR only has passwords of 12 hours, made at each call with the key of the registry. The registries created on GCP and Alibaba Cloud before the version 4.0.33 (EE) or 4.0.23 (CE) have to renew their credentials once.

The content of a bucket or of a registry is read with its own keys, which the API finds from the token of the caller (`X-User-Token` or `X-Auth-Token`). Without keys, these endpoints answer a 405 (`no_credentials_to_explore`):

| Endpoint | Answer |
|---|---|
| `GET /v1/bucket/{provider}/{region}/{id}/objects?path=&cursor=` | a page of the folders and files of a folder |
| `GET /v1/bucket/{provider}/{region}/{id}/download?path=` | a temporary address (15 minutes) to download a file straight from the provider |
| `GET /v1/registry/{provider}/{region}/{id}/images?cursor=` | a page of the images |
| `GET /v1/registry/{provider}/{region}/{id}/images/versions?image=&cursor=` | a page of the versions of an image: digest, tags, size |

`next` is the `cursor` of the following page. The administrators have the same ones under `/v1/admin/bucket/{id}` and `/v1/admin/registry/{id}`. The keys of the registries of IONOS and of Alibaba Cloud can't list the images: the API uses its own ones for them, and needs `cr:ListRepository`, `cr:GetRepository` and `cr:ListRepositoryTag` at Alibaba Cloud.

The DNS is both the records managed by the administrators and those of the instances, whatever their provider. The zones are in the `dns_zones` of `cloud_environments.yml`. Each custom record has its own Pulumi stack, in the project `dns-records` (`PULUMI_AWS_PROJECT_NAME` and `PULUMI_GCP_PROJECT_NAME` change it for AWS and GCP).

The [documentation](https://www.cwcloud.tech/docs/tutorials/selfhosted/configuration) has the variables and the `cloud_environments.yml` of each one.

The plugins of Pulumi aren't in the image: when it starts, the API downloads in the background those of the drivers of `cloud_environments.yml` (`PULUMI_PLUGINS_PRELOAD=false` waits for their first use instead). It needs an access to `get.pulumi.com` and `github.com`. A volume on `/root/.pulumi/plugins` keeps them between two containers.

## The message brokers of the FaaS

`adapters.pubsub`, in `cloud_environments.yml`, is the broker of the invocations: `nats`, `jetstream`, `redis`, `redisstream`, `kafka`, `pulsar`, `rabbitmq`, or `log` for the tests. The API, the consumer and the scheduler need the same one.

| Adapter | Variables |
| --- | --- |
| `nats`, `jetstream` | `NATS_URL`, `NATS_CREDS_BASE64` |
| `redis`, `redisstream` | `REDIS_URL`, `REDIS_PASSWORD` |
| `kafka` | `KAFKA_BROKERS`, `KAFKA_USERNAME`, `KAFKA_PASSWORD`, `KAFKA_SASL_MECHANISM`, `KAFKA_TLS`, `KAFKA_CA_CERT_BASE64`, `KAFKA_TOPIC_PARTITIONS`, `KAFKA_TOPIC_REPLICATION` |
| `pulsar` | `PULSAR_URL`, `PULSAR_TOKEN`, `PULSAR_NAMESPACE`, `PULSAR_CA_CERT_BASE64` |
| `rabbitmq` | `RABBITMQ_URL`, `RABBITMQ_CA_CERT_BASE64`, `RABBITMQ_QUEUE_TYPE` |

The [documentation](https://www.cwcloud.tech/docs/tutorials/selfhosted/configuration/pubsub) describes each one.

## Getting started with docker

### Prepare configurations

```shell
cp .env.dist .env
cp cloud_environments_local.yml.dist cloud_environments_local.yml
```

You can let run the API with thoses files, and you can also update the configurations or environment variables inside those files if needed.

### Run the containers

```shell
docker compose -f docker-compose-local.yml up --build --force-recreate
```

### Test the database

```shell
$ docker exec -it comwork_cloud_db psql -U cloud cloud
psql (13.9 (Debian 13.9-1.pgdg110+1))
Type "help" for help.

cloud=# \d
                      List of relations
 Schema |               Name               |   Type   | Owner 
--------+----------------------------------+----------+-------
 public | access                           | table    | cloud
 public | access_id_seq                    | sequence | cloud
 public | api_keys                         | table    | cloud
 public | api_keys_id_seq                  | sequence | cloud
 public | bucket                           | table    | cloud
 public | bucket_id_seq                    | sequence | cloud
 public | consumption                      | table    | cloud
 public | environment                      | table    | cloud
 public | environment_id_seq               | sequence | cloud
 public | flyway_schema_history            | table    | cloud
```

### Init the FaaS token

```shell
docker exec -it comwork_cloud_db psql -U cloud cloud -c "INSERT INTO public.api_keys(name, access_key, secret_key, user_id) VALUES('faas', 'faas_access', 'faas_secret', (select id from public.user where is_admin = True and confirmed = True limit 1))"
```

### Test the API

```shell
$ curl localhost:8000/v1/health
{"alive":true, "ip":"172.21.0.1","status":"ok"}
$ curl localhost:8000/v1/manifest
{"sha": "unknown yet", "tag": "unknown yet"}
```

You can open the swagger GUI in your browser with this URL: http://localhost:5002

### Test the front (fullstack dev)

You can also run the front following the `README.md` of this repository: https://github.com/cwcloudtech/cwcloud-ui

And updating this environment variable: `REACT_APP_APIURL=http://localhost:5002`

### Unit tests

Here's how to run the unit test locally:

```shell
docker compose -f docker-compose-build.yml up --build --abort-on-container-exit comwork_cloud_tests
```

## Linter

For our project, we're using `gofmt` and `go vet`. Here's how to run it locally:

```shell
docker compose -f docker-compose-build.yml up --build --abort-on-container-exit comwork_cloud_linter
```

## Security Scan

For our project, we're using `gosec`, a tool designed to find common security issues in Go code. Here's how to run it locally:

```shell
docker compose -f docker-compose-build.yml up --build --abort-on-container-exit comwork_cloud_gosec
```

We're also using `trivy` in our CICD pipelines which is scanning the CVE inside the installed packages on docker containers.

## Documentation

The restful API documentation is available here: https://www.cwcloud.tech/docs/tutorials/api/

You can also see the Swagger interface contracts here:
* Production environment (`ce` branch): https://api.cwcloud.tech
* Preproduction environment (`ce-dev` branch): https://api.cwcloud.tech

## Architectures
### Database
![database schema](./img/database_schema.png)

This diagram is generated from the migrations (it only needs docker and python). Run this after every new migration and commit the image with it:

```shell
./ci/database-schema.py
```

### FaaS
![faas schema](./img/faas_architecture.png)

## Observability

Cwcloud-api is providing a `/metrics` http endpoint that can be scrapped by Prometheus:

![prometheus](./img/prometheus.png)

If you're running locally with docker compose, you can access to Jaegger UI here: http://localhost:9090

And can also send the metrics and some traces through OTLP/Grpc. Here's example of traces with Jaegger:

![jaegger](./img/jaegger.png)

If you're running locally with docker compose, you can access to Jaegger UI here: http://localhost:16686

