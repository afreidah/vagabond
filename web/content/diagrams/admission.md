---
title: "Admission and Ranking"
linkTitle: "Admission and Ranking"
description: "Interactive diagram of how one task is admitted against every provider through 17 checks in four tiers, then scored, ordered by tier mode and selected."
weight: 3
---

How one task is placed: every provider, or each node of a `containerd` or `firecracker` provider, runs 17 checks in four tiers, the candidates that pass every check are scored and ordered by the tier mode, and the first in the ranking is selected. `job plan` and dispatch run the same two steps, and so do the deployer, the proxy's routes and a pool placing a service's instance. **Hover over any component** for implementation details.

{{< diagram >}}

<script>
window.vagabondDiagram = {
  roles: { scorer: 'background' },

  source: [
    'flowchart TD',
    '    TASK([Task request<br>scheduler.Request]):::entry --> ADMIT[Admit<br>every check, every provider]:::process',
    '    INPUTS[(Provider inputs<br>one per provider)]:::storage --> ADMIT',
    '    ADMIT -->|each provider| CK_ALLOW',
    '    ADMIT -->|agent nodes| MEMBER[Each node judged<br>as the provider]:::process',
    '    MEMBER -->|each node| CK_ALLOW',
    '',
    '    subgraph POLICY [Policy]',
    '        CK_ALLOW["allowlist<br>not-allowlisted"]:::check --> CK_COST["cost<br>cost-policy"]:::check',
    '    end',
    '    subgraph AVAIL [Availability]',
    '        CK_ENABLED["enabled<br>provider-disabled"]:::check --> CK_NODE["node enabled<br>node-disabled"]:::check',
    '        CK_NODE --> CK_HEALTHY["healthy<br>provider-unhealthy"]:::check',
    '    end',
    '    subgraph MISMATCH [Mismatch]',
    '        CK_DRIVER["driver<br>driver-unsupported"]:::check --> CK_ARCH["arch<br>arch-unsupported"]:::check',
    '        CK_ARCH --> CK_IMAGE["image<br>image-unsupported"]:::check',
    '        CK_IMAGE --> CK_NETWORK["network<br>network-unsupported"]:::check',
    '        CK_NETWORK --> CK_VAULT["vault<br>vault-unsupported"]:::check',
    '        CK_VAULT --> CK_FILES["files<br>files-unsupported"]:::check',
    '        CK_FILES --> CK_SERVICE["service<br>service-unsupported"]:::check',
    '        CK_SERVICE --> CK_RESOURCES["resources<br>resources-exceeded"]:::check',
    '        CK_RESOURCES --> CK_DURATION["duration<br>duration-exceeded"]:::check',
    '        CK_DURATION --> CK_ATTRIBUTE["attribute<br>attribute-unknown"]:::check',
    '        CK_ATTRIBUTE --> CK_CONSTRAINT["constraint<br>constraint-unmet"]:::check',
    '    end',
    '    subgraph CAPACITY [Capacity]',
    '        CK_QUOTA["quota<br>quota-exhausted"]:::check',
    '    end',
    '    CK_COST --> CK_ENABLED',
    '    CK_HEALTHY --> CK_DRIVER',
    '    CK_CONSTRAINT --> CK_QUOTA',
    '',
    '    CK_QUOTA -->|every check passed| CAND[Candidates<br>providers and nodes]:::success',
    '    CK_QUOTA -->|any check failed| REJ[Rejections<br>first reason, rest in Also]:::reject',
    '',
    '    CAND --> HEADROOM["headroom<br>free_quota_percent / 100"]:::scorer',
    '    CAND -->|affinities declared| AFFINITY["affinity<br>matched / total weight"]:::scorer',
    '    CAND -->|weighted mode| TIERSC["tier<br>place in the tier span"]:::scorer',
    '    HEADROOM --> MEAN[Score<br>mean of applied scorers]:::process',
    '    AFFINITY --> MEAN',
    '    TIERSC --> MEAN',
    '    MEAN --> MODE{Tier mode}:::decision',
    '    MODE -->|strict| STRICT[Tier ascending,<br>then score]:::process',
    '    MODE -->|weighted| WEIGHTED[Score alone]:::process',
    '    STRICT --> RANKING[Ranking<br>selected, then fallbacks]:::success',
    '    WEIGHTED --> RANKING',
    '',
    '    RANKING --> PLANOUT[job plan<br>prints, reserves nothing]:::process',
    '    REJ --> PLANOUT',
    '    RANKING -->|ranked order| DISPATCH[Dispatch<br>reserve and submit]:::process',
  ].join('\n'),

  info: {
    TASK: {
      title: 'Task Request',
      badge: 'entry', badgeText: 'entry point',
      body: '<p><code>scheduler.NewRequest</code> builds one request per task from the task, its job&rsquo;s <code>routing</code> block and the server&rsquo;s tier mode. Everything a checker reads is derived once, before any provider is considered.</p><p>From the job file: <code>driver</code>, the <code>image</code> in the driver config, <code>resources.cpu</code> (millicores), <code>resources.memory</code> (MiB), <code>timeout</code>, <code>network</code>, <code>execution.architecture</code>, whether the task has a <code>vault</code> block, and routing&rsquo;s <code>providers</code>, <code>max_cost_usd</code>, <code>strategy</code>, <code>tiers</code>, constraints and affinities.</p><p>The request also carries the task&rsquo;s <code>quota.Usage</code>, its declared CPU, memory and timeout, so the quota check, <code>provider.free_quota_percent</code> and the dispatch reservation price the same charge. An unparseable timeout counts as none. A service&rsquo;s task is priced as one block the proxy reserves before a provider takes its requests (<code>plugin.ServiceBlock</code>): a minute of each of its <code>max_instances</code> at the declared CPU and memory, and <code>concurrency</code> &times; <code>max_instances</code> requests.</p><p><a href="../../docs/job-specification/#routing-block">routing block &rarr;</a></p>'
    },
    INPUTS: {
      title: 'Provider Inputs',
      badge: 'storage', badgeText: 'snapshot',
      body: '<p><code>registry.Inputs</code> builds one <code>scheduler.Input</code> per configured provider: its capability snapshot, <code>enabled</code>, health, <code>meta</code>, <code>tier</code>, its quota pools with their usage, and the namespace&rsquo;s share of them with its usage.</p><p>Capabilities come from the last refresh, every minute on the server. A <code>containerd</code> or <code>firecracker</code> provider is read live from its connected nodes on every plan, so a node that just joined or filled up is seen at once.</p><p>Usage comes from the ledger&rsquo;s in-memory snapshot: dispatch re-reads it from the store before admitting each task, and <code>job plan</code> uses the copy the server re-reads every 15 seconds.</p><p><a href="../quotas/">Quota accounting diagram &rarr;</a></p>'
    },
    ADMIT: {
      title: 'Admit',
      badge: 'process', badgeText: 'pure function',
      body: '<p><code>scheduler.Admit</code> runs all 17 checkers against every provider, in a fixed order, without stopping at the first rejection. The first failure sets the rejection&rsquo;s reason and detail; each later failure is recorded as a code alone in <code>Also</code>.</p><p>It calls no provider, reads no clock and reserves nothing. <code>job plan</code>, <code>POST /v1/jobs/plan</code> and dispatch call the same function, as do the deploy pass, the proxy&rsquo;s routes refresh and a pool placing a service&rsquo;s instance.</p><p>A <code>containerd</code> or <code>firecracker</code> provider with connected nodes is judged node by node. Every other provider, including a <code>containerd</code> or <code>firecracker</code> provider with no nodes, is judged once.</p><p><a href="../../docs/scheduling/#checkers">Checkers &rarr;</a></p>'
    },
    MEMBER: {
      title: 'Agent Node',
      badge: 'process', badgeText: 'per node',
      body: '<p>Each connected node of a <code>containerd</code> or <code>firecracker</code> provider runs all 17 checks as if it were the whole provider: its own capability snapshot, <code>node.label.*</code> attributes and operator state, with the provider&rsquo;s allowlist, <code>enabled</code>, health, tags and quota. A node&rsquo;s maximums are its free room, so a busy node fails <code>resources</code> for a task that fits it idle.</p><p>Every node that passes is a candidate of its own (<code>scheduler.Candidate.Node</code>), ranked with its own labels, so a <code>node.label.*</code> affinity can put one node ahead of another. A plan lists each as <code>&lt;provider&gt;/&lt;node&gt;</code>.</p><p>When no node passes, the provider takes the rejection of the node with the fewest failed checks, the first on a tie, its detail prefixed <code>closest node &lt;name&gt;: </code>.</p><p><a href="../agents/">Agents and pools diagram &rarr;</a></p>'
    },
    CK_ALLOW: {
      title: 'allowlist',
      badge: 'check', badgeText: 'policy, check 1',
      body: '<p>Rejects with <code>not-allowlisted</code> when <code>routing.providers</code> is non-empty and does not name the provider. An absent or empty list admits every provider.</p><p>Policy runs first, so a provider the job excluded is reported as excluded rather than as unsuitable for a job that was never routed there.</p><p>Detail: <code>The job routes only to &lt;providers&gt;.</code></p>'
    },
    CK_COST: {
      title: 'cost',
      badge: 'check', badgeText: 'policy, check 2',
      body: '<p>Rejects with <code>cost-policy</code> when the provider&rsquo;s <code>estimated_cost</code> exceeds the job&rsquo;s <code>max_cost_usd</code> (default 0).</p><p>Every provider publishes an estimated cost of 0, so this check passes for every job.</p><p>Detail: <code>This provider charges &lt;cost&gt; per execution and the job allows &lt;max&gt;.</code></p>'
    },
    CK_ENABLED: {
      title: 'enabled',
      badge: 'check', badgeText: 'availability, check 3',
      body: '<p>Rejects with <code>provider-disabled</code> when the provider is configured <code>enabled = false</code>, or an operator turned it off with <code>vagabond provider disable</code>. Transient: turning it back on admits the same job.</p><p>A provider with <code>enabled = false</code> is never refreshed, so its snapshot is empty; one disabled through the API keeps being refreshed. Availability runs before the capability checks so that it is reported as disabled, not as <code>driver-unsupported</code>.</p><p>Detail: <code>An operator disabled this provider in configuration.</code>, or <code>alice disabled this provider at 2026-11-21T10:00:00Z.</code> for one disabled through the API, with <code>An operator</code> when the request presented neither a token nor a client certificate.</p>'
    },
    CK_NODE: {
      title: 'node enabled',
      badge: 'check', badgeText: 'availability, check 4',
      body: '<p>Rejects with <code>node-disabled</code> when the candidate is a node of a <code>containerd</code> or <code>firecracker</code> provider that an operator turned off with <code>vagabond node disable</code> or <code>vagabond node drain</code>. Transient: <code>node enable</code> admits the same job, and the rest of the pool still takes work meanwhile. Passes for every provider not made of nodes.</p><p>The registry sets <code>Member.Disabled</code> from the store&rsquo;s <code>disabled</code> table, keyed by node name, so the setting outlives the agent&rsquo;s connection.</p><p>Detail: <code>alice disabled this node at 2026-11-21T10:00:00Z.</code>, with <code>An operator</code> when the request presented neither a token nor a client certificate.</p>'
    },
    CK_HEALTHY: {
      title: 'healthy',
      badge: 'check', badgeText: 'availability, check 5',
      body: '<p>Rejects with <code>provider-unhealthy</code> when the provider&rsquo;s last capability refresh failed. Transient. An unhealthy provider keeps its last snapshot, which the checks after this one would otherwise judge it on.</p><p>A <code>containerd</code> or <code>firecracker</code> provider with no connected nodes is unhealthy.</p><p>Detail: <code>This provider did not answer its last capability refresh.</code></p>'
    },
    CK_DRIVER: {
      title: 'driver',
      badge: 'check', badgeText: 'mismatch, check 6',
      body: '<p>Rejects with <code>driver-unsupported</code> when the provider does not offer the task&rsquo;s driver: <code>container</code>, <code>function</code> or <code>worker</code>.</p><p>A mismatch is permanent for the pairing; only a change to the job fixes it. The tier runs cheapest first: set membership, feature bits, integer comparisons, then constraint evaluation.</p><p>Detail: <code>The task uses the &lt;driver&gt; driver and this provider offers &lt;drivers or none&gt;.</code></p>'
    },
    CK_ARCH: {
      title: 'arch',
      badge: 'check', badgeText: 'mismatch, check 7',
      body: '<p>Rejects with <code>arch-unsupported</code> when the task sets <code>execution.architecture</code> and the provider does not offer it. A task with no architecture passes everywhere.</p><p>Detail: <code>The task requires &lt;arch&gt; and this provider offers &lt;architectures or none&gt;.</code></p>'
    },
    CK_IMAGE: {
      title: 'image',
      badge: 'check', badgeText: 'mismatch, check 8',
      body: '<p>Rejects with <code>image-unsupported</code> when the task names an image and the provider lacks <code>plugin.FeatureArbitraryImages</code>. A task with no image passes everywhere.</p><p>Separate from <code>driver</code>: a provider can offer the task&rsquo;s driver and still run only its own images. One shared check, <code>lacks</code>, runs this, <code>network</code>, <code>vault</code>, <code>files</code> and <code>service</code>, each over its own feature bits.</p><p>Detail: <code>The task runs &lt;image&gt; and this provider runs only its own images.</code></p>'
    },
    CK_NETWORK: {
      title: 'network',
      badge: 'check', badgeText: 'mismatch, check 9',
      body: '<p>Rejects with <code>network-unsupported</code> when the task sets <code>internet = true</code> and the provider lacks <code>plugin.FeatureInternetEgress</code>, or <code>private = true</code> and it lacks <code>plugin.FeaturePrivateNetwork</code>. One check covers both bits; the detail names internet first.</p><p>Only an explicit <code>true</code> is a requirement. An absent value or <code>false</code> passes everywhere.</p>'
    },
    CK_VAULT: {
      title: 'vault',
      badge: 'check', badgeText: 'mismatch, check 10',
      body: '<p>Rejects with <code>vault-unsupported</code> when the task has a <code>vault</code> block and the provider lacks <code>plugin.FeatureVault</code>. A task with no <code>vault</code> block passes everywhere.</p><p>No plugin sets the bit. The registry adds it to the provider, and to each node of a <code>containerd</code> or <code>firecracker</code> provider, when the provider block sets <code>vault = true</code>.</p><p>Detail: <code>The task reads secrets from Vault, and this provider is not set to take them.</code></p>'
    },
    CK_FILES: {
      title: 'files',
      badge: 'check', badgeText: 'mismatch, check 11',
      body: '<p>Rejects with <code>files-unsupported</code> when a template sets <code>destination</code> and the provider lacks <code>plugin.FeatureFiles</code>. A task whose templates write no file passes everywhere.</p><p>The pool sets the bit on every node of a <code>containerd</code> or <code>firecracker</code> provider, whose executor writes the files under the task&rsquo;s <code>/local</code> and <code>/secrets</code>. No cloud provider sets it.</p><p>Detail: <code>The task&rsquo;s templates write files, and this provider places none.</code></p>'
    },
    CK_SERVICE: {
      title: 'service',
      badge: 'check', badgeText: 'mismatch, check 12',
      body: '<p>Rejects with <code>service-unsupported</code> when the task is a service job&rsquo;s, carrying a <code>service</code> block, and the provider lacks <code>plugin.FeatureServices</code>. A batch task passes everywhere. Not transient: the deployer removes a deployment from a provider rejected this way.</p><p>The pool sets the bit on each node of a <code>containerd</code> or <code>firecracker</code> provider whose executor <code>serves</code>: containerd unless its agent runs with <code>-host-network</code>, vagabond-firecracker always. No cloud provider sets it.</p><p>Detail: <code>The task is a service, and this provider hosts none.</code></p><p><a href="../../docs/services/">Services &rarr;</a></p>'
    },
    CK_RESOURCES: {
      title: 'resources',
      badge: 'check', badgeText: 'mismatch, check 13',
      body: '<p>Rejects with <code>resources-exceeded</code> when <code>resources.cpu</code> or <code>resources.memory</code> exceeds the provider&rsquo;s maximum. CPU is checked first and the detail names the first that fails.</p><p>A task that declares no CPU or memory is checked at the provider&rsquo;s default size where it publishes one (agent nodes, Cloud Run and Code Engine do), otherwise at 0. No advertised maximum admits any size; a maximum of 0 admits nothing.</p><p>Detail: <code>The task asks for &lt;n&gt; millicores and this provider allows &lt;max&gt;.</code>, or <code>declares none and is sized at</code> for a default size.</p>'
    },
    CK_DURATION: {
      title: 'duration',
      badge: 'check', badgeText: 'mismatch, check 14',
      body: '<p>Rejects with <code>duration-exceeded</code> when the task&rsquo;s <code>timeout</code> exceeds the provider&rsquo;s maximum duration, so a provider never kills a task before its own timeout.</p><p>Skipped when the provider publishes no maximum, the task sets no timeout, or the timeout does not parse; job validation reports that.</p><p>Detail: <code>The task\'s 20m0s timeout exceeds the 15m0s this provider allows.</code></p>'
    },
    CK_ATTRIBUTE: {
      title: 'attribute',
      badge: 'check', badgeText: 'mismatch, check 15',
      body: '<p>Rejects with <code>attribute-unknown</code> when a constraint or affinity names an attribute Vagabond does not publish. The verdict is the same on every provider, so a misspelling reads as a job file to fix rather than as a capacity problem.</p><p>Exempt: <code>provider.meta.*</code>, the provider&rsquo;s <code>meta</code> block, and <code>node.label.*</code>, a node&rsquo;s labels from the agent&rsquo;s <code>-label</code> flags.</p><p>Runs before <code>constraint</code>, since an attribute that does not exist cannot fail to match. Job validation already refuses the same names as <code>Unknown constraint attribute</code> or <code>Unknown affinity attribute</code>, so this check is the backstop.</p>'
    },
    CK_CONSTRAINT: {
      title: 'constraint',
      badge: 'check', badgeText: 'mismatch, check 16',
      body: '<p>Rejects with <code>constraint-unmet</code> when a constraint evaluates false against the provider&rsquo;s attributes: the capability snapshot, <code>provider.free_quota_percent</code> for this task, <code>provider.tier</code>, <code>provider.meta.*</code> and, on a node of a <code>containerd</code> or <code>firecracker</code> provider, <code>node.label.*</code>.</p><p>Constraints are evaluated in declaration order and the first that fails is reported. An absent attribute satisfies only <code>!=</code> and <code>is_not_set</code>.</p><p><a href="../../docs/job-specification/#operators">Operators &rarr;</a></p>'
    },
    CK_QUOTA: {
      title: 'quota',
      badge: 'check', badgeText: 'capacity, check 17',
      body: '<p>Rejects with <code>quota-exhausted</code> when the task&rsquo;s charge does not fit a pool it charges, <code>used + charge &gt; limit</code>: the provider&rsquo;s pools first, then the namespace&rsquo;s share. Transient: a period reset can admit the same job.</p><p>Applies only when <code>max_cost_usd</code> is unset or 0; a job that will pay passes at any usage. A provider with no pools, or a task that charges none of them, passes. For a service the charge is one block, so a provider without room for another block is rejected here. The deployer still deploys to it, since the rejection is transient, but the proxy sends it no requests until it has room.</p><p>Capacity runs last, so a provider that cannot run the task at all reports why rather than its remaining allowance.</p><p><a href="../quotas/">Quota accounting diagram &rarr;</a></p>'
    },
    CAND: {
      title: 'Candidates',
      badge: 'success', badgeText: 'admitted',
      body: '<p>Every provider that passed all 17 checks, and every node of a <code>containerd</code> or <code>firecracker</code> provider that did, sorted by provider name, a provider&rsquo;s nodes kept in its <code>placement</code> order, so a plan of the same inputs is byte-identical and can be diffed in CI.</p><p>A candidate embeds the input it was admitted from, with the capability snapshot cloned, so scoring reads the same quota usage, tags, tier and node labels. It carries the estimated cost and, for a node, its name (<code>Candidate.Node</code>).</p>'
    },
    REJ: {
      title: 'Rejections',
      badge: 'reject', badgeText: 'rejected',
      body: '<p>One per provider that failed a check, sorted by provider name: <code>Reason</code>, the first failure&rsquo;s code; <code>Detail</code>, its sentence; and <code>Also</code>, every later code in check order.</p><p><code>quota-exhausted</code>, <code>provider-disabled</code>, <code>node-disabled</code> and <code>provider-unhealthy</code> are transient. When no provider is admitted and at least one provider failed only transient checks, its <code>Reason</code> and every code in <code>Also</code>, the plan is <code>Retryable</code>.</p><p>A service is deployed to every admitted provider and to every provider rejected only for transient reasons (<code>Plan.Deployable</code>), so a provider turned off or unhealthy for a while keeps its deployment and takes requests again once the reason clears.</p><p><a href="../../docs/scheduling/#reason-codes">Reason codes &rarr;</a></p>'
    },
    HEADROOM: {
      title: 'headroom',
      badge: 'scorer', badgeText: 'scorer, always',
      body: '<p><code>clamp(free_quota_percent / 100)</code>, the base scorer of <code>free-first</code>, the only strategy.</p><p><code>free_quota_percent</code> is the lowest remaining percentage, floored, among the pools this task charges, across the provider&rsquo;s pools and the namespace&rsquo;s share. A provider with no pools, or none the task charges, scores 1.00. For a service it is the room left for one more block.</p><p>Preferring the most allowance left spends widely eligible providers first and keeps the others for work that can run nowhere else.</p><p><a href="../../docs/quotas/#headroom">Headroom &rarr;</a></p>'
    },
    AFFINITY: {
      title: 'affinity',
      badge: 'scorer', badgeText: 'scorer, when declared',
      body: '<p>The summed weight of satisfied affinities over the summed weight of all of them. <code>weight</code> defaults to 50 and must be positive. An unsatisfied affinity adds nothing and never rejects.</p><p>A node of a <code>containerd</code> or <code>firecracker</code> provider is scored with its own <code>node.label.*</code> attributes, so a label affinity ranks the nodes carrying the label first.</p><p>Applied only when the job declares at least one affinity. A job with none has no affinity scorer, rather than a 0 averaged in.</p><p>Affinities weighted 75 and 25, where only the first matches, score 0.75.</p>'
    },
    TIERSC: {
      title: 'tier',
      badge: 'scorer', badgeText: 'scorer, weighted only',
      body: '<p><code>(highest tier &minus; tier) / (highest tier &minus; lowest tier)</code> over this task&rsquo;s candidates: the lowest tier scores 1.00 and the highest 0.00. When every candidate is in one tier, each scores 1.00.</p><p>Applied only under <code>weighted</code> tiers. Measured over candidates only, so a rejected provider&rsquo;s tier changes no one&rsquo;s score. Candidates in tiers 0, 1, 2 score 1.00, 0.50, 0.00.</p>'
    },
    MEAN: {
      title: 'Score',
      badge: 'process', badgeText: 'arithmetic mean',
      body: '<p>A candidate&rsquo;s score is the mean of the scorers that apply, each in [0, 1]: <code>mean(headroom, affinity, tier)</code>, affinity only when declared and tier only when weighted. The mean keeps scores on one scale however many scorers apply.</p><p>A plan prints <code>round(score &times; 100)</code>. <code>-verbose</code> prints each scorer to two decimals under its candidate.</p>'
    },
    MODE: {
      title: 'Tier Mode',
      badge: 'decision', badgeText: 'ordering',
      body: '<p>The first that is set: the job&rsquo;s <code>routing { tiers = ... }</code>, the server&rsquo;s <code>scheduling { tiers = ... }</code>, then <code>strict</code>.</p><p>A provider&rsquo;s <code>tier</code> is the operator&rsquo;s preference, lower first, default 0. These provider tiers are unrelated to the four check tiers above. With no <code>tier</code> set anywhere, every provider is in tier 0 and both modes rank the same.</p><p><a href="../../docs/scheduling/#tiers">Tiers &rarr;</a></p>'
    },
    STRICT: {
      title: 'strict',
      badge: 'process', badgeText: 'default mode',
      body: '<p>Tier ascending, then score descending. Every candidate in tier 0 ranks ahead of every one in tier 1, whatever their scores; scores order providers within a tier.</p><p>A higher tier is reached only when every lower-tier provider was rejected or, at dispatch, refused a reservation or failed.</p>'
    },
    WEIGHTED: {
      title: 'weighted',
      badge: 'process', badgeText: 'tier as a scorer',
      body: '<p>Score descending, with the <code>tier</code> scorer averaged in, so a higher tier with more headroom can outrank a lower one.</p><p>Candidates in tiers 0, 1 and 2 with 16%, 80% and 90% headroom score 58, 65 and 45, and tier 1 is selected. Under <code>strict</code> the tier 0 provider would be.</p>'
    },
    RANKING: {
      title: 'Ranking',
      badge: 'success', badgeText: 'selection',
      body: '<p>Every candidate, best first. The first is selected; the rest are kept so dispatch can fall back to them in order.</p><p>The sort is stable over candidates already ordered by provider name, a provider&rsquo;s nodes in its <code>placement</code> order (<code>spread</code>: most free memory first; <code>pack</code>: least), so ties rank in that order. With no candidates nothing is selected.</p><p>The estimated cost is the selected provider&rsquo;s <code>estimated_cost</code>, 0 for every provider, printed as <code>free</code>.</p>'
    },
    PLANOUT: {
      title: 'job plan Output',
      badge: 'process', badgeText: 'cli',
      body: '<p>Per task, a header <code>&lt;job&gt;.&lt;task&gt; (&lt;driver&gt;)</code>, candidates in ranked order (<code>admitted</code>, <code>tier &lt;n&gt;</code>, <code>score &lt;n&gt;</code>, <code>observed &lt;time&gt;</code>), a node as <code>&lt;provider&gt;/&lt;node&gt;</code>, then rejections by name (<code>rejected</code>, reason, detail).</p><p>Then <code>Tiers: &lt;mode&gt;</code>, <code>Selected: &lt;provider&gt;</code> and <code>Estimated cost: free</code>; for a service, <code>Deploys to: &lt;providers&gt;</code> and <code>Requests go first to: &lt;provider&gt;</code> in place of the last two; or <code>No provider can run this task.</code>, followed by <code>At least one provider was rejected only for reasons that may clear, so this may be admitted later.</code> when the plan is retryable.</p><p>Nothing is reserved. Exit status is 0 when every task has a selection and 1 otherwise. <code>-verbose</code> adds each scorer and each rejection&rsquo;s other codes.</p><p><a href="../../docs/scheduling/#job-plan-output">job plan output &rarr;</a></p>'
    },
    DISPATCH: {
      title: 'Dispatch',
      badge: 'process', badgeText: 'hand-off',
      body: '<p>Dispatch re-reads the usage snapshot, calls the same <code>Admit</code> and <code>Rank</code>, and tries candidates in ranked order, each at most once.</p><p>Every attempt reserves quota, and for a node room on it, before submitting. A refused reservation, of quota or of room, moves to the next candidate without spending a retry attempt; when every candidate refuses, the task fails with <code>no provider can run this task</code>.</p><p><a href="../task-path/">Task path diagram &rarr;</a></p>'
    }
  }
};
</script>

## Legend

| Node | Meaning |
|------|---------|
| <span class="dg-swatch dg-entry"></span> | Entry point |
| <span class="dg-swatch dg-storage"></span> | Snapshot input |
| <span class="dg-swatch dg-process"></span> | Processing step |
| <span class="dg-swatch dg-filter"></span> | Admission check and its reason code |
| <span class="dg-swatch dg-decision"></span> | Decision |
| <span class="dg-swatch dg-background"></span> | Scorer |
| <span class="dg-swatch dg-success"></span> | Admitted / ranked |
| <span class="dg-swatch dg-reject"></span> | Rejected |
