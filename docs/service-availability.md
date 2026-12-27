# Check a local application's readiness

[Русский](service-availability.ru.md)

Use this optional check when Blue SOC runs on the **same host** as an application you control. An idle access log cannot tell you whether the application is ready. This check answers one narrower question. Can the application on the approved local port return its expected label and a successful response?

A successful check says nothing about DNS, Internet access, the public certificate, a checkout or the availability of the entire host. For any of these use a separate observer outside that host. A failed check is an operational signal. It does not establish an intrusion and cannot enable traffic controls.

## Prepare one local endpoint

Choose an unprivileged port for your application. Allow only a local listener. The endpoint must accept a read-only `GET /healthz` without a login, cookie, request body or side effects. Return HTTP 200 or 204 and a single `X-Blue-SOC-Service` header containing the exact workspace, service ID and environment. Send the same label with an HTTP 503 during maintenance. Keep the response tiny. A label avoids mistaking a different process for this application. It is not a credential. Trust the local account, listener and operators.

For a synthetic service named `shop`, an application handler could send the following response.

```http
HTTP/1.1 204 No Content
X-Blue-SOC-Service: svc-site/shop/production
Cache-Control: no-store
Connection: close
```

## Approve one connector

The local operator adds an input to the private `-service-inputs` configuration. The file belongs to the account running the service. Use mode 0600 and a private directory. Keep existing workspaces, inputs and receivers. Restart only the appropriate Blue SOC service to load the new file. Never point the check at the panel, a receiver or a protected administration port. The example assumes the application already listens on `127.0.0.1:8211`.

```json
{
  "workspaces": ["svc-site"],
  "inputs": [
    {
      "workspace": "svc-site",
      "service": "shop",
      "environment": "production",
      "source": "readiness",
      "resource": "app",
      "format": "availability",
      "local_check": { "port": 8211 }
    }
  ]
}
```

Each service can have one configured check, up to 16 in a panel. Use a distinct port in the range 1024–65535. Do not set `path`, `fleet` or a process list. A configuration change cannot redirect an existing monitor. Revoke the old reader, use a new source ID in the operator file and confirm it again.

1. In **Services**, open **Add Infrastructure**. Select the configured live application check, review the workspace, service and environment, and confirm permission for periodic requests. Only the local owner or a workspace administrator can register this source. The private file alone starts no checks.
2. Look for the first completed check, HTTP code, latency and last confirmed success. A healthy **reader** can report an unhealthy **application**. A monitor alone never turns on log coverage or increases your request count.
3. In **Notifications**, choose the service's configured receiver, enable updates and include medium severity. Test delivery. A receipt records acceptance by the channel. A separate person acknowledges it in the console.
4. Pause in **Infrastructure** before maintenance. A response already in flight cannot update the evidence after pause or revocation. Resume starts a new sequence and requires a fresh result. Revocation is permanent for the source ID. It preserves previous evidence and never sends a recovery message on its own.

## Interpret the evidence

| Observation | What to check next |
| --- | --- |
| Waiting | Check the registration and service process. No completed result is available yet. |
| HTTP 200 or 204 with the exact label | Local readiness confirmed at the displayed time. Check the public route independently. |
| Other HTTP code with the exact label | Review the application's status, dependencies and any planned deployment. No redirect is followed. |
| Connection failure or timeout | Check the local listener and its service. A missing response does not identify the cause. |
| Missing, repeated or different label | Identity is unknown. Verify the service mapping before trusting the response. |
| Reader stopped, configuration changed or storage full | Readiness is unknown. Check the operator file, service and free space before drawing conclusions. |

The worker allows at most two simultaneous checks. It waits 30 seconds after each completed attempt. Requests time out after two seconds. A timestamp in the future or a result over 75 seconds old cannot prove current readiness. The last observed success can still be displayed. The stored row includes an ID, source and service scope, timestamps, outcome, optional HTTP status and latency in milliseconds. The worker discards response text, received headers, addresses and raw error messages.

Two consecutive failures of one approved source within 90 seconds open one `availability_failed` case. More failures remain searchable and update the counter. The original pair stays attached to the case. A later successful response from that source records recovery without closing the analyst's case. One failure, a duplicate or a silent monitor cannot establish an episode or a recovery.

Run `make verify-protection-readiness` with the [Team lab prerequisites](protection-lab.md). The separate check uses two loopback applications, an isolated Linux guest, Nginx, disposable PostgreSQL and SQLite and a local receiver. It temporarily removes access to the synthetic application's own log, checks both 503 responses, restarts the panel and confirms recovery, delivery and unchanged orders at the other site. No customer data or external target is involved.
