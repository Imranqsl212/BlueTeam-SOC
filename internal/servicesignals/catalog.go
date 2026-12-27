package servicesignals

// Rule explains a fixed detector in the service view. The separate case
// regression editor never changes an active operational rule.
type Rule struct {
	ID        string   `json:"id"`
	Revision  string   `json:"revision"`
	Severity  string   `json:"severity"`
	Required  []string `json:"required"`
	GroupBy   string   `json:"group_by"`
	Condition string   `json:"condition"`
	Reason    string   `json:"reason"`
	Next      string   `json:"next"`
	Positive  string   `json:"positive"`
	Negative  string   `json:"negative"`
	Late      string   `json:"late"`
}

const Revision = "service-v1"

// Catalog returns a fresh copy so information for one service can never
// change the effective rule set of another.
func Catalog() []Rule {
	return []Rule{
		{ID: AuthDenials, Revision: Revision, Severity: "high", Required: []string{"nginx", "app"}, GroupBy: "route",
			Condition: "At least 5 requests in 60 seconds. At least 4 and at least half are paired application denials with proxy 401 or 403. If the preceding minute has 5 pairs, the share must also rise by 25 percentage points.",
			Reason:    "A refusal can prevent customers from signing in. A recent deployment lowers urgency to medium.",
			Next:      "Compare both records of each refusal with the previous minute and check release notes.",
			Positive:  "6 paired denials in 8 requests after a minute without refusals.",
			Negative:  "More traffic with normal outcomes, unpaired 401s or a stable refusal share.",
			Late:      "A late counterpart can confirm a refusal. More evidence can correct an assessment without removing analyst notes."},
		{ID: AdminChange, Revision: Revision, Severity: "high", Required: []string{"app or linux"}, GroupBy: "source, outcome and route",
			Condition: "An explicit admin_success or role_changed outcome in a login or application request.",
			Reason:    "A privileged operation warrants a review of the authorized change.",
			Next:      "Confirm the operator, approved time and request with the service owner.",
			Positive:  "The application records a role_changed event.",
			Negative:  "HTTP 200 alone or an ordinary successful sign-in.",
			Late:      "The latest explicit outcome for this group wins. Silence cannot confirm recovery."},
		{ID: APIErrors, Revision: Revision, Severity: "medium", Required: []string{"nginx or app"}, GroupBy: "route",
			Condition: "At least 5 requests in 60 seconds. At least 3 and 30% return 5xx with a rise of 20 percentage points when the preceding minute has 5 requests. Alternatively p95 reaches 1000 ms and doubles versus at least 5 prior requests.",
			Reason:    "This measures availability. A deployment or upstream failure may explain the change.",
			Next:      "Check service health and deployment times. Confirm the cause independently.",
			Positive:  "3 of 10 requests return 502 after 10 successful requests.",
			Negative:  "One slow request or 10 additional successes.",
			Late:      "The adjacent time windows are recalculated. At least 5 requests, 90% success and p95 below 1000 ms can show recovery."},
		{ID: Stopped, Revision: Revision, Severity: "medium", Required: []string{"linux"}, GroupBy: "source and unit",
			Condition: "A service_stop or service_failed record names a monitored unit.",
			Reason:    "A stopped dependency can interrupt the site.",
			Next:      "Confirm maintenance plans, unit state and application health separately.",
			Positive:  "A monitored unit reports a failure.",
			Negative:  "The same unit starts after the stop.",
			Late:      "The latest event time decides. A start from a different unit or an older start cannot clear it."},
		{ID: FileReview, Revision: Revision, Severity: "medium", Required: []string{"linux", "fleet", "file_check"}, GroupBy: "source and approved file label",
			Condition: "A monitored file differs from its approved digest or could not be checked.",
			Reason:    "The approved version could not be confirmed. An update or a permissions change may explain the result.",
			Next:      fileNext,
			Positive:  "The latest sample differs from the approved release, or the collector reports a read error.",
			Negative:  "The file still matches the approved digest after a metadata change.",
			Late:      "Recovery needs a later matching observation of this file. At equal times, a difference takes precedence over a read error, then a match."},
		{ID: Unexpected, Revision: Revision, Severity: "medium", Required: []string{"linux", "expected_processes"}, GroupBy: "source and process",
			Condition: "A process start or observation names a process outside this source's nonempty list.",
			Reason:    "The observed workload has diverged from its owner-approved profile.",
			Next:      "Check packaging, service ownership and planned changes.",
			Positive:  "A worker appears on a node configured to expect only server.",
			Negative:  "The process is on the list or the owner supplied no list.",
			Late:      "Only the latest matching observation is shown. Missing events cannot prove a process exited."},
		{ID: Lost, Revision: Revision, Severity: "medium", Required: []string{"live reader"}, GroupBy: "source",
			Condition: "The reader reports loss of visibility for an enabled source.",
			Reason:    "During a gap, low request counts cannot establish availability or recovery.",
			Next:      "Check the last successful read, permissions, agent heartbeat and backlog.",
			Positive:  "The configured live log becomes unavailable.",
			Negative:  "A readable quiet access log or an operator pause.",
			Late:      "A later confirmed recovery by the same reader can clear the signal. Old records cannot."},
		{ID: ContainerRestarts, Revision: Revision, Severity: "medium", Required: []string{"docker"}, GroupBy: "source and container reference",
			Condition: "At least 3 distinct Docker restart events for one container in 60 seconds.",
			Reason:    "Repeated restarts may interrupt the service. The reason for each restart is unknown.",
			Next:      "Compare the deployment timeline, health checks and restart policy.",
			Positive:  "Three restarts of one container within 45 seconds.",
			Negative:  "Three starts, repeated copies of one event or restarts of different containers.",
			Late:      "The latest qualifying window is kept. A quiet period cannot show recovery."},
		{ID: Availability, Revision: Revision, Severity: "medium", Required: []string{"availability"}, GroupBy: "source and application resource",
			Condition: "Two consecutive local readiness checks failed within 90 seconds.",
			Reason:    "The local application did not confirm readiness. Its public route may behave differently.",
			Next:      "Check the approved process, its readiness response and recent deployments.",
			Positive:  "One identified 503 response followed by a timeout 30 seconds later.",
			Negative:  "One timeout, a duplicate, different applications or a successful check between failures.",
			Late:      "The latest check time wins. Only an identified success restores readiness. Silence cannot establish recovery."},
		{ID: CloudChange, Revision: Revision, Severity: "medium", Required: []string{"cloudtrail"}, GroupBy: "source, resource reference and action",
			Condition: "A management request names one resource, explicitly reports readOnly=false and has no reported error.",
			Reason:    "A write request is recorded. Its effect on the actual resource remains unconfirmed.",
			Next:      "Check the audit identity, ticket and current resource state with the owner.",
			Positive:  "An UpdateRole management request for one resource with an explicit write flag.",
			Negative:  "A read, reported error, missing flag or ambiguous resource.",
			Late:      "The latest matching request is shown. A later read cannot establish the result of a write."},
	}
}

// Definition is also used when recording the exact rule description that
// accompanied an assessment, independently of the editable regression rule.
func Definition(id string) (Rule, bool) {
	for _, r := range Catalog() {
		if r.ID == id {
			return r, true
		}
	}
	return Rule{}, false
}
