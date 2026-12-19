Feature: Typed answers, as an option a customer adds to the stack

  @decided 2026-09-25: typed-decision models such as Jev are offered to a
  customer as an optional service beside the stack, never as part of its core.
  A customer who does not add it runs exactly the stack they ran before. One
  who does gets a service that asks typed questions (a choice, a score, a yes
  or no) and answers each with a probability, reachable over HTTP and over MCP,
  with the input it sends out, the money it spends and the answers it gives all
  governed and recorded. The model behind it is a backend that can be swapped;
  the question templates are the contract.

  # @test:TestAChoiceQuestionIsAnsweredWithAProbabilityForEveryOption
  Scenario: A question is answered with a probability, not a sentence
    Given a template asking which of three classes a request belongs to
    When an agent asks it about a request
    Then the answer names one class
    And carries a probability for every class, summing to one
    And names the backend and the model version that produced it

  # @test:TestOnlyTheFieldsATemplateNamesReachTheBackend
  Scenario: Only what the question needs leaves the box
    Given a template that names two fields of the state it may send
    When it is asked with a state holding five fields
    Then the backend receives those two fields and nothing else
    And the answer says how many fields were held back

  # @test:TestAFailingBackendGivesUnansweredAndNeverAGuess
  Scenario: No answer is better than an invented one
    Given a backend that fails, times out, or returns no probabilities
    When a question is asked
    Then the service answers "unanswered" with the reason
    And no probability is returned at all

  # @test:TestTheServiceRefusesToStartWithoutANamedBackend
  Scenario: A paid backend is always somebody's explicit choice
    Given no backend is configured
    When the service is started
    Then it refuses to start and says which setting is missing

  # @test:TestTheHourlyCapRefusesTheCallAfterTheLimit
  Scenario: Spend is capped before anyone asks for a cap
    Given the default hourly limit on calls
    When one more question than the limit is asked in an hour
    Then that question is refused as over the cap, before any backend is called

  # @test:TestEveryAnswerAndRefusalIsRecordedWithoutTheState
  Scenario: Every answer is on the record, and the input is not
    Given the journal is switched on
    When a question is answered, and another is refused
    Then each leaves one event naming the agent, the template and its version
    And the record holds a hash of what was sent, never the state itself

  # @test:TestAnEventWithNoAgentIsSkippedAndCounted
  Scenario: An answer nobody can be named for is counted, not attributed
    Given a credential that names no agent
    When it asks a question
    Then the question is answered
    And no event is written under an invented agent
    And the skip is counted where the operator can see it

  # @test:TestIdentityComesFromTheCredentialNeverFromAHeader
  Scenario: Who is asking comes from the credential
    Given a credential bound to one agent
    When a request also carries a header claiming to be another agent
    Then the answer and its record name the agent the credential belongs to

  # @test:TestAWideBindWithNoCredentialRefusesToStart
  Scenario: The service is never an open door on a network
    Given the service is told to listen beyond loopback
    And no client credential is configured
    When it is started
    Then it refuses to start unless the operator said so explicitly

  # @test:TestAnOutcomeIsScoredAgainstTheVersionItWasAskedUnder
  Scenario: A later truth is matched to the question actually asked
    Given an answer given under one version of a template
    And the template has since changed
    When the true outcome for that answer arrives
    Then it is recorded against the version the answer was given under

  # @test:TestAFreeFormQuestionIsRefusedUnlessSwitchedOn
  Scenario: Questions come from templates unless the operator opens it up
    Given free-form questions are not switched on
    When a caller sends a question that is not a template
    Then it is refused and nothing leaves the box

  # @test:TestTheMCPToolAnswersTheSameAsTheHTTPRoute
  Scenario: An agent can reach it as an MCP tool
    Given an MCP client with a valid credential
    When it lists the tools and calls the ask tool with a template and a state
    Then it gets the same typed answer the HTTP route would give

  # @test:TestEveryToolSchemaIsValidJSONSchemaForStrictClients
  Scenario: A strict MCP client such as Claude Code accepts the tool list
    Given typryx publishes tools/list over MCP
    When a tool has no required arguments
    Then its schema names an empty array, never a JSON null
    And every name a tool's schema requires is one of its own properties

  # @test:TestConnectPrintsReadyToPasteConfiguration
  Scenario: A customer gets the configuration for their client from one command
    Given a customer picked a client: Claude Code, tokenfuse, or plain curl
    When they run typryx connect for that client
    Then they get a ready-to-paste command and configuration for it
    And no real key is ever printed, only a placeholder and where to set it

  # @test:TestTheManifestMatchesWhatTheBinaryReads
  Scenario: What the service declares about itself is true
    Given the component manifest
    When the binary is built and started
    Then every variable it reads is declared, and every declared one is read

  # @test:TestTheAnswerIsDerivedFromTheProbabilitiesNotTakenFromTheBackend
  Scenario: The answer comes from the probabilities, not from what the backend claims
    Given a backend that returns a valid probability distribution
    And the same backend also claims a different answer outright
    When a question is asked
    Then the answer served is the one the probabilities actually point to

  # @test:TestAnAnswerWrittenAfterATornLineSurvivesTheNextRestart
  Scenario: An answer written after a crash is still there after the next restart
    Given a ledger whose last line was cut short by a crash
    When the service starts again and answers a new question
    Then the earlier, complete answer is still on record
    And the new answer is written cleanly, not merged with the wreckage

  # @test:TestASecondOutcomeForTheSameAnswerIsRefused
  Scenario: A truth is counted once
    Given an answer that already has a recorded outcome
    When another outcome arrives for that same answer
    Then it is refused, even after the service has restarted

  # @test:TestTheProbabilityComesFromTheLabelTokensLogprobs
  Scenario: A local model answers with a probability read from its own token probabilities
    Given a local OpenAI-compatible model server with no data leaving the machine
    And a question whose options are relabelled as single letters
    When the server reports its own token probabilities for those letters
    Then the answer's probability for each option comes from that model's own numbers
    And nothing about the model's own prose is ever trusted

  # @test:TestLowLabelMassIsUnansweredNotRenormalized
  Scenario: A model that wants to answer something else is unanswered, not forced into an option
    Given a local model whose top tokens mostly do not match any lettered option
    When it is asked a question
    Then the result is unanswered, with a reason
    And the little probability mass that did land on an option is never stretched to sum to one anyway

  # OpenAI is retiring the models this backend could reach, and the models that
  # replace them refuse its request. What each one accepts was read off the live
  # API on 2026-11-06, one parameter changed at a time.

  # @test:TestNothingConfiguredSendsTheRequestAnOlderServerAlreadyAccepts
  Scenario: A deployment that changed nothing keeps sending the request it always sent
    Given the openai-logprobs backend, pointed at a local model or an older hosted one
    And none of the request settings is set
    When a question is asked
    Then the request is byte for byte the one this backend has always sent

  # @test:TestACurrentModelIsAskedTheWayItAccepts
  Scenario: A current OpenAI model answers through the backend itself, with nothing in between
    Given a server that refuses max_tokens, refuses more than five alternatives, and reports token probabilities only with reasoning switched off
    And the three request settings are set for it
    When a question is asked
    Then the model answers
    And the probability still comes from that model's own token probabilities

  # @test:TestEachRequestSettingMovesOnlyItsOwnField
  Scenario: Each request setting changes its own field and no other
    Given one server that accepts one of the newer fields and refuses another
    When only one request setting is set
    Then only that field of the request changes

  # @test:TestOnlyTheFirstTokenIsReadWhenTheModelWritesMore
  Scenario: A model given room to write more is still judged on its first token alone
    Given a model allowed more than one token
    When it writes prose first and the letter after it
    Then the result is unanswered
    And the letter it wrote later is never read

  # @test:TestTheLogprobsACurrentOpenAIModelActuallyReturnedAreAccepted
  Scenario: A near-certain answer rounded a hair above zero is still an answer
    Given a server that reports token probabilities in small fixed steps
    When a near-certain letter comes back a few steps above zero
    Then the answer stands, and is not thrown away as a broken distribution

  # @test:TestLoadConfigRefusesABadOpenAIRequestSetting
  Scenario: A request setting no server could use stops the service at start
    Given a request setting outside its range, or not a plain word
    When the service starts
    Then it refuses to start, naming the setting

  # @test:TestTheOpenAIRequestSettingsReachTheWire
  Scenario: What an operator configured is what reaches the server
    Given the three request settings set in the environment
    When the running service asks its backend a question
    Then the request on the wire carries all three

  # @test:TestADistributionRoundedToFourDecimalsIsAnsweredAsReturned
  Scenario: A server that rounds its probabilities is still answered, exactly as it sent them
    Given a typed-decision server that rounds each probability to four decimals
    When its probabilities for a question sum to 0.9999 or 1.0001
    Then the question is answered with those probabilities exactly as returned
    And a set that sums further than 0.001 from one is still unanswered, with a reason

  # @test:TestAnOperatorCanSeeWhetherAModelsProbabilitiesCanBeTrusted
  Scenario: An operator can see whether a model's probabilities can be trusted
    Given a template, backend and model with enough recorded outcomes
    When the operator runs typryx calibration
    Then they see its accuracy, its confidence, and a calibration verdict
    And nothing about it is buried where only a developer would look

  # @test:TestAnOverconfidentSourceIsFlagged
  Scenario: A model that says 99 percent and is right far less often is flagged
    Given a template, backend and model that states 99 percent confidence
    And its actual hit rate is far below that
    When the operator runs typryx calibration with a calibration bound
    Then that group's verdict is drift

  # @test:TestTwoModelsAreNeverScoredAsOne
  Scenario: Two models are never scored as one
    Given the same template answered by two different models
    And their calibration is opposite
    When calibration is computed
    Then each model gets its own row, never averaged together

  # @test:TestTooFewTruthsGiveNoVerdict
  Scenario: Too few truths give no verdict
    Given a template, backend and model with fewer recorded outcomes than the minimum
    When calibration is computed
    Then that group's verdict is insufficient
    And no calibration bound is judged against it

  # @test:TestTheRequestCarriesTheStateAsAnObjectAndOneQuestion
  Scenario: Jev answers through the same governed door as every other backend
    Given a template that names two fields of the state it may send
    And Jev is the configured backend
    When it is asked with a state holding more fields than the template names
    Then Jev receives only the already-governed egress, never the raw state
    And its answer is mapped into the same probability shape every backend gives

  # @test:TestARetryNeverCrossesTheDeadline
  Scenario: A rate-limited Jev call is retried, briefly, and never past the caller's deadline
    Given Jev responds that it is rate limited or overloaded
    When a question is asked with a short deadline
    Then Jev retries briefly, with a backoff between attempts
    But it never waits past the caller's own deadline for one more attempt

  # @test:TestTheRecordedModelIsTheServedVersion
  Scenario: The Jev version that answered is what calibration scores
    Given Jev's response names the concrete model version that actually answered
    When the answer is recorded
    Then the recorded model is the version Jev served, not the name that was configured
    And calibration groups by that served version, never by the configured name alone

  # @decided 2026-09-25: typryx is offered in three data modes (without it,
  # with a local model, with a hosted model), and choosing a hosted backend
  # is the customer's own explicit decision to send the named fields to a
  # named processor. See README's "Where your data goes".

  # @test:TestEveryStarterTemplateLoads
  Scenario: Every starter template loads
    Given the starter catalog in examples/templates, the same directory the image ships
    When it is checked
    Then every template in it loads without error
    And the catalog holds at least one template

  # @test:TestNoStarterTemplateNamesAnIdentifyingField
  Scenario: A starter template never asks for an identifying field
    Given the starter catalog in examples/templates
    When each template's fields are checked against the identifying-field denylist
    Then none of them names an email, a name, a phone number, or another field that identifies a person or a customer

  # @test:TestTheServiceRefusesToStartWithoutANamedBackend
  Scenario: Nothing chooses a backend for the operator
    Given no TYPRYX_BACKEND is set
    When the service starts
    Then it refuses to start rather than picking a default, paid or not

  # @test:TestARefusalIsLoggedWithItsMachineCodeNeverItsMessage
  Scenario: An operator can tell why the model server said no
    Given a model server, or a tokenfuse gateway in front of it, that refuses a call with a machine code such as metering_required
    When typryx's backend gets that answer
    Then the caller gets an unanswered backend_error as before
    And the operator's log says the server refused the call, with its status and its machine code
    And the text of the server's message reaches neither the log nor the caller

  # @test:TestAJevRefusalIsLoggedWithItsMachineCodeNeverItsMessage
  Scenario: The same holds when Jev says no
    Given Jev refuses a call with a machine code and a message
    When typryx's jev backend gets that answer
    Then the operator's log says the server refused the call, with its status and its machine code
    And the message text reaches neither the log nor the caller

  # @decided 2026-09-25: tokenfuse is not changed for typryx. typryx joins it
  # by configuration and by headers tokenfuse already reads: an operator who
  # points TYPRYX_OPENAI_URL at a tokenfuse gateway and opts in can make
  # typryx's own spend visible on tokenfuse's side of the door, priced by a
  # configured rate, and bounded by a daily cap.

  # @test:TestMeteringHeadersAreNeverSentWhenTheFlagIsOff
  Scenario: A hosted endpoint never sees typryx's identifiers by default
    Given the openai-logprobs backend, pointed at any OpenAI-compatible endpoint
    And no TYPRYX_OPENAI_METER_HEADERS is set
    When a question is asked, with a run id and an agent identity both present
    Then neither a run id nor an agent id is ever sent to the endpoint

  # @test:TestMeteringHeadersCarryTheCallersRunIDAndAgentIDWhenOn
  Scenario: An operator can make typryx's own spend visible to a metering gateway
    Given the openai-logprobs backend, pointed at a metering gateway such as tokenfuse
    And TYPRYX_OPENAI_METER_HEADERS is switched on
    When a question is asked by an agent, carrying a run id
    Then the gateway receives that run id and that agent's identity as headers it already reads
    And the gateway's own budget can now see this call as typryx's spend

  # @test:TestOpenAICostIsInputTokensTimesTheConfiguredPriceNeverSwapped
  Scenario: A local model's spend is priced when a price is configured
    Given the openai-logprobs backend with an input and an output price configured
    When a question is answered and the response reports how many tokens it used
    Then the answer's cost is the input tokens times the input price plus the output tokens times the output price

  # @test:TestTheDailyUsdCapRefusesTheCallAfterTheLimitIsReached
  Scenario: Spend can be capped per day
    Given a daily USD spend cap, and today's spend already at that cap
    When one more question is asked
    Then it is refused as over the daily spend cap, before any backend is called

  # @test:TestLoadConfigRefusesAPositiveMaxUsdPerDayOnTheStubBackend
  Scenario: A daily cap over a backend that reports no cost measures nothing
    Given a backend that always reports its cost as zero
    And a daily USD spend cap is configured anyway
    When the service starts
    Then it refuses to start, naming the cap and the backend

  # @decided 2026-09-25: typryx joins tokenfuse's MCP broker by
  # configuration alone; tokenfuse itself is not changed. The broker
  # forwards a brokered call with only a content-type header, but on
  # tools/call it resolves a handle anywhere inside params, including
  # inside _meta, from its own vault first.

  # @test:TestAcceptKeyInMetaOnAuthenticatesToolsCallFromMeta
  Scenario: typryx behind a credential-blind broker still knows who is asking
    Given TYPRYX_ACCEPT_KEY_IN_META is switched on
    And a tools/call carries no X-Typryx-Key header
    When its params carry the credential under _meta instead
    Then the call is answered under the agent that credential is bound to

  # @test:TestAcceptKeyInMetaInitializeAndToolsListNeedNoCredential
  Scenario: With the flag on, listing what can be asked needs no credential
    Given TYPRYX_ACCEPT_KEY_IN_META is switched on
    When a client calls initialize or lists the tools, with no credential at all
    Then it gets a real answer, since neither one reaches a backend or names an agent

  # @test:TestAcceptKeyInMetaHeaderWinsOverMetaAndMetaIsStripped
  Scenario: A header always wins over a credential carried in _meta
    Given TYPRYX_ACCEPT_KEY_IN_META is switched on
    And a tools/call carries both an X-Typryx-Key header and a _meta credential
    When the call is answered
    Then it is answered under the header's own agent, never the one in _meta

  # @test:TestAcceptKeyInMetaMetaKeyNeverReachesTheMCPHandler
  Scenario: A credential carried in _meta never lingers where it was asked
    Given TYPRYX_ACCEPT_KEY_IN_META is switched on
    When a tools/call's credential arrives under _meta
    Then it is removed from the request before anything downstream sees it
    And it never appears in the journal, the ledger, an error, or the response

  # @test:TestAcceptKeyInMetaOffKeepsTodaysBehavior
  Scenario: With the flag off, a credential in _meta is worth nothing
    Given TYPRYX_ACCEPT_KEY_IN_META is not set
    And a tools/call carries a valid credential only under _meta
    When the call arrives with no X-Typryx-Key header
    Then it is refused exactly as it always was

  # @decided 2026-09-30: a customer may keep a local training log of their
  # own questions, off by default, and train a model of their own on it with
  # their own hardware. typryx does not train or ship models. The log holds
  # only what left the box under the template's own allowlist, never what a
  # backend answered, and the export pairs it with truths a human posted, so
  # a hosted backend's answer can never become a training label through it.

  # @test:TestTheTrainingLogIsOffUnlessADirectoryIsNamed
  Scenario: The training log is off unless a directory is named
    Given TYPRYX_TRAINING_DIR is not set
    When the service starts
    Then no training log is open
    And no directory or file is created
    And the boot line says the training log is off

  # @test:TestTheTrainingLogIsOffByDefaultInTheRealBinary
  Scenario: The real binary writes no training data by default
    Given the built binary started with no TYPRYX_TRAINING_DIR
    When it answers a question
    Then nothing is written beside the ledger or in its working directory

  # @test:TestAnAnsweredAskIsWrittenToTheTrainingLog
  Scenario: An answered question is appended to the training log
    Given TYPRYX_TRAINING_DIR names a directory
    When a templated question is answered
    Then one line is appended naming the answer, the template and its version, the type, the backend and the model
    And it holds the state that was sent to the backend

  # @test:TestOnlyEgressedFieldsReachTheTrainingLog
  Scenario: A field the template holds back never reaches the training log
    Given a template that names one field
    And a question whose state carries two more
    When the question is answered
    Then the training line's state holds only the named field

  # @test:TestTheTrainingLogNeverCarriesABackendAnswerOrProbabilities
  Scenario: A backend's answer and probabilities are never written
    Given a backend that answers with distinctive probabilities
    When the question is answered
    Then the training line carries neither the answer nor any probability

  # @test:TestThePackagesCannotSeeABackendAnswer
  Scenario: The training code cannot even name a backend's answer
    Given the packages that write and export the training log
    When their dependencies are listed
    Then neither the backend package nor the ledger package is among them

  # @test:TestUnansweredAndRefusedAsksAreNotWrittenToTheTrainingLog
  Scenario: Only answered questions are written
    Given a question the backend failed, left without probabilities, or answered badly
    And questions refused before any backend was asked
    When each is processed
    Then the training log gains no line for any of them

  # @test:TestAFreeformAskIsNotWrittenToTheTrainingLog
  Scenario: A question with no template is not written
    Given freeform questions are switched on
    When one is answered
    Then the training log gains no line, since there is no allowlist or template version to train against

  # @test:TestAnExistingTrainingFileIsNarrowedToPrivate
  Scenario: A training file that already exists with wider permissions is made private
    Given a training file left readable by others, for example restored from a backup
    When the log is opened
    Then the file is readable and writable by its owner only

  # @test:TestTheTrainingDirIsPrivateAndTheFileIsPrivate
  Scenario: The training data is readable by its owner only
    Given a training directory that does not exist yet
    When the log is opened and written
    Then the directory is created private to its owner
    And the file is readable and writable by its owner only

  # @test:TestATornTrainingTailIsTruncatedBeforeTheNextWrite
  Scenario: A crash mid-write cannot corrupt the next line
    Given a training file whose last line was cut short
    When the service opens it and answers another question
    Then the fragment is removed first and the new line stands on its own

  # @test:TestATrainingLogWriteFailureNeverTurnsAnAnswerIntoARefusal
  Scenario: A failing training log never costs a caller their answer
    Given a training log that can no longer be written
    When a question is answered
    Then the caller still gets the answer
    And the lost line is counted

  # @test:TestTheBootLineSaysWhereTheTrainingLogIsAndNeverWhatIsInIt
  Scenario: The boot line names the training directory and never its contents
    Given a training directory that already holds a line
    When the service starts with the log on
    Then the boot line says where the log is
    And nothing from inside it is logged

  # @test:TestExportJoinsByAnswerIDAndLabelsWithTheHumanTruth
  Scenario: The export pairs each state with the truth a human posted
    Given answers in the training log and truths posted to the outcome route
    When the training set is exported
    Then each row holds the template, its version, the type, the state, and the truth as its label

  # @test:TestExportSkipsAnAnswerWithNoTruthAndCountsIt
  Scenario: An answer nobody has judged yet is left out and counted
    Given an answer with no truth posted
    When the training set is exported
    Then it is not in the output
    And it is counted per template as skipped for having no truth

  # @test:TestExportNeverUsesABackendAnswerAsALabel
  Scenario: A hosted backend's answer can never become a label
    Given a ledger whose answers carry a backend's confident answer
    And no truth posted for them
    When the training set is exported
    Then nothing is exported
    And where a human truth disagrees with the backend, the label is the human truth

  # @test:TestExportSkipsATruthScoredAgainstAnotherTemplateVersion
  Scenario: A truth for a different version of the question is not paired
    Given a truth recorded against another template version than the training line
    When the training set is exported
    Then that pair is skipped and counted, not guessed at

  # @test:TestExportRefusesAnAnswerIDThatAppearsTwice
  Scenario: An ambiguous answer id is never exported
    Given an answer id that appears twice in the training log, and another with two truths
    When the training set is exported
    Then neither is exported, and each is counted

  # @test:TestExportSurvivesHostileLines
  Scenario: Garbage in either file cannot crash or pollute the export
    Given hundreds of mangled training and outcome files
    When the training set is exported from each
    Then it never fails, and every row it writes is complete with a label of the right shape

  # @test:TestExportIsReadOnlyOnBothDirectories
  Scenario: Exporting changes nothing on disk
    Given a training log and a ledger, each with a torn last line
    When the training set is exported
    Then every file in both directories is byte for byte what it was

  # @test:TestTheTrainingLogLoopRunsThroughTheRealBinary
  Scenario: The whole loop runs on the built binary
    Given the built binary with a ledger and a training directory
    And two answered questions, one of which a human then judges
    When the training set is exported
    Then one row comes out, labelled with the human's truth
    And no held-back field, probability, or backend answer is anywhere in the files

  # @test:TestTheRiskClassTemplateIsTheOneTheEvalsetMeasured
  Scenario: The risk-class question that ships is the question that was measured
    Given the starter catalog
    When the action.risk_class template is read
    Then it asks about a pending tool call from its tool, arguments and target
    And offers exactly the five options read_only, reversible_change, destructive, external_send and financial
    And every instruction and criterion is word for word what the evaluation set measured

  # @test:TestTheRiskClassTemplateSendsToolArgumentsAndTargetAndNothingElse
  Scenario: Asking about a tool call sends the call and nothing around it
    Given the action.risk_class template
    When it is asked about a call whose state also carries a credential and an email address
    Then the backend receives the tool, the arguments as the object they were, and the target
    And the credential and the email address are held back and counted

  # @test:TestEveryOtherRouteIsForwardedByteForByte
  Scenario: The proxy in front of wardryx changes nothing it does not have to
    Given typryx's wardryx-proxy in front of wardryx
    When any request other than a decide with a tool call passes through it
    Then wardryx receives the same method, path, query, headers and body, and the caller receives wardryx's response untouched

  # @test:TestADecideWithoutAToolCallIsForwardedUntouched
  Scenario: A decide request with no tool call is not looked at twice
    Given a decide request whose body has no tool call
    When it passes through the proxy
    Then wardryx receives exactly the bytes the caller sent, and typryx is never asked

  # @test:TestADecideWithAToolCallGetsTheSignalAppended
  Scenario: A tool call gets a risk signal on its way to wardryx
    Given a decide request carrying a tool call, and a typryx that answers in time
    When it passes through the proxy
    Then wardryx receives the same request with one more signal, naming the risk class, its probability, typryx as the source and the answer id
    And typryx was asked only the tool, the arguments and the target

  # @test:TestAnythingButACleanAnswerLeavesTheBodyUntouched
  Scenario: No answer from typryx means no change to the request
    Given a backend that fails, answers nothing, outlasts the ask timeout, has spent its cap, or is sent more than the template allows
    When a decide request with a tool call passes through the proxy
    Then wardryx receives exactly the bytes the caller sent

  # @test:TestTruncatedArgumentsAreNeverAskedAbout
  Scenario: A call whose arguments were cut off is never classified from its name
    Given a tool call marked as having truncated arguments
    When it passes through the proxy
    Then typryx is not asked and wardryx receives the request untouched

  # @test:TestATruncatedCallIsCountedAsSkippedAndNeverLogsItsArguments
  Scenario: A cut-off call is counted, and its arguments are written nowhere
    Given tool calls marked as having truncated arguments, each carrying an argument value
    When they pass through the proxy
    Then each one is counted as skipped for truncated arguments, and no argument value reaches the log

  # @test:TestRapidTruncatedSkipsLogOneLineWithTheCountSuppressed
  Scenario: A burst of cut-off calls writes one log line, and every call is still counted
    Given five tool calls marked as having truncated arguments, arriving within one interval
    When they pass through the proxy
    Then the stats count all five, and the log holds one line for them that reports nothing held back

  # @test:TestASkipAfterTheIntervalLogsAgainWithTheSuppressedCount
  Scenario: A cut-off call after the interval is logged again, with the count held back
    Given a burst of cut-off calls, then a call once the interval has passed, then the clock set back
    When they pass through the proxy
    Then each line written reports how many skips it held back since the line before, and the clock set back does not silence the log

  # @test:TestMutatedBodiesNeverComeOutAsAnythingButTheOriginalOrOneMoreSignal
  Scenario: Hostile bodies come out as they went in, or with one more signal
    Given two hundred seeded mutations of a valid decide body
    When each passes through the proxy
    Then wardryx receives either the original bytes or the same object with exactly one more signal, and nothing crashes

  # @test:TestAuthorizationIsForwardedAndNeverLoggedOrRecorded
  Scenario: The caller's wardryx credential passes through and is never kept
    Given a request carrying a wardryx Authorization header and typryx's own credential
    When it passes through the proxy
    Then wardryx receives the Authorization header and never typryx's credential
    And neither a credential nor the tool arguments reach the log or the journal

  # @test:TestTheDefaultTransportDialsOnlyTheConfiguredUpstream
  Scenario: The caller's wardryx credential never connects to any address but wardryx's
    Given the proxy's own transport, and an address that is not wardryx's
    When the transport is asked to connect to that other address
    Then the connection is refused, and wardryx's own address is still reachable

  # @test:TestWardryxBeingDownIsA502NotAnAnswer
  Scenario: A wardryx that cannot be reached is a 502, so the caller's own fail mode decides
    Given a wardryx that is down
    When any request passes through the proxy
    Then the caller receives a 502 that does not name the upstream

  # @test:TestTheProxyRefusesAWideBindWithNoCredentialLikeTheServiceDoes
  Scenario: The proxy is as hard to open by accident as the service
    Given the proxy told to bind a non-loopback address with no credential configured
    When it is started
    Then it refuses, unless a credential is configured or the operator said so by name

  # @test:TestAnUnusableProxySettingRefusesToStartNamingTheVariable
  Scenario: An unusable proxy setting stops it and names the variable
    Given no upstream, a malformed one, a timeout outside its bounds, or a template that is not a choice over tool, arguments and target
    When the proxy is started
    Then it refuses and names the variable

  # @test:TestTheProxyRunsAsARealProcessAndSignsADecide
  Scenario: The built binary does all of this as a process
    Given typryx wardryx-proxy started with the stub backend in front of a stand-in for wardryx
    When a decide request with a tool call and a health check pass through it
    Then the decide request arrives with a signal, the health check untouched, and neither the credential nor the arguments are in the output or the journal

  # Run J1 on 2026-12-10 put the proxy in AWS eu-central-1 in front of the hosted
  # Jev API: with an ask timeout of 150 ms most decisions reached wardryx without a
  # signal. The default has to fit such a deployment, and an operator has to see
  # the share of decisions that got no answer in time.

  # @test:TestTheDefaultAskTimeoutFitsAJevCallFromAFarRegion
  Scenario: The default ask timeout fits a backend reached from a far region
    Given the proxy started with no ask timeout of its own
    When its configuration is read
    Then the ask timeout is at least twice the slowest Jev call measured from eu-central-1, and an operator's own setting still wins

  # @test:TestTheSummaryCountsTheShareOfDecisionsThatGotNoSignal
  Scenario: The proxy says what share of decisions reached wardryx without a signal
    Given decisions that were signed, timed out, failed, or were skipped as truncated
    When the proxy's summary is read
    Then it counts every decision once and gives the share without a signal, the share that timed out and the share unanswered

  # @test:TestAnUnreachableUpstreamIsNotCountedAsADecisionWithoutASignal
  Scenario: A wardryx that cannot be reached is not counted as a decision without a signal
    Given a decision signed by the proxy and a wardryx that cannot be reached
    When the proxy's summary is read
    Then the decision is counted as signed, and the failure to reach wardryx is left to the caller's fail mode

  # @test:TestTheSummaryIsLoggedOncePerIntervalAndWarnsWhenAsksTimedOut
  Scenario: The summary reaches the log once a minute and warns when asks run out of time
    Given decisions arriving over several minutes, some of whose asks run out of time
    When the proxy logs its summary
    Then it writes at most one line a minute, a warning naming the timeout setting when asks timed out since the last line, one more line on request, and never an argument

  # @test:TestNoDecisionsMeansNoSummaryLine
  Scenario: A proxy that saw no decision writes no summary
    Given a proxy that only forwarded requests without a tool call
    When it is asked for its summary
    Then it writes nothing

  # @test:TestACallersOwnDeadlineIsRecordedAsTimeoutNotCanceled
  Scenario: An ask the proxy bounded and that ran out of time is a timeout
    Given a caller that set its own deadline on an ask and a backend slower than that deadline
    When the deadline passes
    Then the ask is unanswered with the reason timeout, in the result and in the journal, not canceled

  # The same run showed a call with arguments over 12 KiB refused by wardryx when
  # it came directly, and held for a person when it came through the tokenfuse
  # broker, which drops such arguments and marks the call. One documented rule now
  # covers both paths.

  # @test:TestArgumentsOverTheCapReachWardryxAsTheBrokerSendsThem
  Scenario: A call with arguments over the cap reaches wardryx the same way on both paths
    Given the same tool call once with its arguments whole and over 12 KiB, and once as the broker sends it
    When both pass through the proxy
    Then wardryx receives the same call both times, without arguments and marked truncated, typryx is not asked, and no argument is logged

  # @test:TestArgumentsAtTheCapAreAskedAboutAndOneByteOverAreNot
  Scenario: The cap is exact
    Given one call whose arguments are exactly 12 KiB and one a byte over
    When they pass through the proxy
    Then the first is asked about and signed with its arguments as they were, and the second is sent without them

  # @test:TestArgumentsAreMeasuredAndSentCompactAsTheBrokerSendsThem
  Scenario: Arguments over the cap only because of their whitespace are sent compact
    Given a call whose arguments fit the cap as compact JSON but not as sent
    When it passes through the proxy, whether or not typryx answers
    Then wardryx receives the arguments compact, as the broker sends them

  # @test:TestArgumentsOverTheCapAreDroppedEvenWhenNoSignalCouldBeAdded
  Scenario: The rule holds even when no signal could be added
    Given a call over the cap that already carries as many signals as wardryx accepts
    When it passes through the proxy
    Then wardryx receives it without its arguments and with its signals as they were

  # @test:TestArgumentsTooLargeForWardryxsBodyCapAreDroppedByTheSameRule
  Scenario: Arguments too large for wardryx's own body cap follow the same rule
    Given a call whose arguments alone are larger than wardryx accepts as a whole request
    When it passes through the proxy
    Then wardryx receives a small request without the arguments rather than refusing a large one

  # @test:TestArgumentsOverTheCapAreDroppedHoweverTheKeyIsSpelled
  Scenario: The arguments are found however their key is spelled
    Given a call over the cap whose arguments key differs from the usual spelling only in case
    When it passes through the proxy
    Then no spelling of the arguments reaches wardryx

  # @test:TestSigningNeverGrowsArgumentsThatFitTheCap
  Scenario: Signing a call never makes its arguments larger
    Given a call whose arguments fit the cap and are full of characters HTML escaping would expand
    When the proxy adds a signal to it
    Then wardryx receives the arguments byte for byte as they were sent

  # @test:TestATruncatedCallThatStillCarriesArgumentsGoesOnWithoutThem
  Scenario: A call marked truncated that still carries arguments goes on without them
    Given a tool call marked arguments_truncated true that still carries its arguments
    When it reaches the proxy
    Then typryx is not asked, and wardryx receives the call with the arguments taken out, as the broker sends a cut call

  # @test:TestABodyOverTheBoundIsRefusedEarlyAndNeverForwarded
  Scenario: A decide body over the broker's bound is refused and never forwarded
    Given a decide body over 16 MiB
    When it reaches the proxy
    Then the caller gets a 413, wardryx sees nothing, and typryx is not asked

  # @test:TestALargeBodyTheRuleDoesNotShortenIsRefusedAsWardryxWould
  Scenario: A large body the arguments rule would not shorten is refused as wardryx would refuse it
    Given a decide body over wardryx's body cap with no named tool call carrying arguments, whose size is not in the arguments, or that is not one JSON object
    When it reaches the proxy
    Then the caller gets a 413 and nothing is forwarded

  # @test:TestAHugeArgumentObjectIsHandledInBoundedMemory
  Scenario: Huge arguments are handled without holding them in memory
    Given a tool call whose arguments are twelve megabytes
    When the proxy handles it
    Then wardryx receives the call with the arguments dropped and marked truncated, and the proxy allocated a small fraction of the body

  # @test:TestALargeBodyFollowsTheSameRuleAsASmallOne
  Scenario: A large body follows the same rule as a small one
    Given large bodies whose arguments are over the cap only by whitespace, are named by an escaped key, or are marked truncated
    When they reach the proxy
    Then each reaches wardryx exactly as the same call in a small body would

  # @test:TestTheScannerAgreesWithEncodingJSON
  Scenario: The scanner reads a large body the way the JSON decoder reads a small one
    Given random decide bodies with nested values, escaped keys, repeated keys and whitespace
    When the scanner reads each and the JSON decoder reads the same
    Then both find the same arguments and the same rest of the body

  # @test:TestTheScannerRefusesWhatIsNotOneBoundedObject
  Scenario: The scanner refuses a large body that is not valid JSON, even in arguments it would drop
    Given large bodies with a bad escape, a cut-off literal, a malformed number, or malformed arguments over the cap
    When the scanner reads them
    Then each is refused as malformed and never passed on

  # @test:TestTheScannerTakesTheLastToolCallWhateverItIs
  Scenario: A later tool_call replaces an earlier one in a large body
    Given a body with a tool call carrying arguments, followed by another tool_call that is null, text, a list or an object without arguments
    When the scanner reads it
    Then the earlier call's arguments are not taken as the body's

  # @test:TestTheScannerStopsAtItsOutputLimitAtEveryByte
  Scenario: The scanner never keeps more of a large body than its bound
    Given a body holding every kind of JSON value, and every output bound short of its length
    When the scanner reads it under each bound
    Then it stops as too large every time, and succeeds at exactly the body's length

  # @test:TestTheScannerRefusesABodyCutOffAtAnyByte
  Scenario: A large body cut off anywhere is malformed
    Given the same body cut off at every byte
    When the scanner reads each piece
    Then each is refused as malformed, never taken as a shorter body

  # @test:TestALargeBodyThatCannotBeReadIsA400
  Scenario: A large body whose read fails part way is refused
    Given a caller that goes away part way through a large decide body
    When the proxy reads it
    Then the caller gets a 400 and wardryx sees nothing

  # @test:TestADecisionIsNotCountedWhileItsAskIsInFlight
  Scenario: An ask in flight is not counted as a decision without a signal
    Given a decision whose ask has reached the backend and not returned
    When the proxy's counts are read
    Then the decision is not counted yet, and once the ask ends it is counted once with its outcome

  # @test:TestTheSummaryWarnsByTheIntervalsTimeoutShare
  Scenario: The summary warns by the share of the interval's decisions that timed out
    Given one timeout in a hundred decisions, then an interval where most asks time out
    When the summary is logged after each interval
    Then the first line is information and the second a warning carrying the interval's timeout share

  # @test:TestTheMetricsCountDecisionsByOutcome
  Scenario: The metrics count decisions by outcome
    Given decisions that were signed, timed out, failed, or were skipped as truncated
    When the metrics are read
    Then they give the decisions, the signalled, each reason without a signal, the asks and the ask timeout, and nothing a request carried

  # @test:TestTheMetricsKeepUpstreamFailuresApart
  Scenario: A wardryx that cannot be reached has its own counter
    Given a decision and a wardryx that cannot be reached
    When the metrics are read
    Then the failure is counted as an upstream failure and never as a decision without a signal

  # @test:TestTheMetricsAnswerOnlyGETOnTheirPath
  Scenario: The metrics answer only a read of their own path
    Given the metrics handler
    When it is asked with GET, HEAD, POST, or for another path
    Then GET and HEAD of /metrics are answered, a POST is refused, and another path is not found

  # @test:TestTheProxyMetricsAreOffUnlessAnAddressIsNamed
  Scenario: The metrics listener is off unless an address is named
    Given the proxy started with and without TYPRYX_PROXY_METRICS_ADDR
    When its runtime is built
    Then there is no metrics listener without the variable, and with it the counters are served on that address and named in the boot line

  # @test:TestAnUnusableMetricsAddressRefusesToStartNamingTheVariable
  Scenario: An unusable metrics address refuses to start
    Given TYPRYX_PROXY_METRICS_ADDR that is not host:port, has a bad port, or is the proxy's own address
    When the proxy starts
    Then it refuses with exit 2 naming the variable

  # @test:TestTheProxyServesItsMetricsOnTheirOwnAddress
  Scenario: The real proxy serves its metrics on their own address
    Given the built binary started with a metrics address and a decide request signed through it
    When the metrics address is read
    Then it counts one decision, one signalled and one ask, and shows no credential and no argument

  # wardryx reads the members of a decide body in any letter case, and of two
  # that differ only in case it keeps the last. The proxy has to find the same
  # member wardryx will act on, or a caller's own signals are lost under the one
  # the proxy appends.

  # @test:TestASignalsKeyInAnotherLetterCaseKeepsTheCallersOwnSignals
  Scenario: A caller's own signals under SIGNALS are kept when typryx's is appended
    Given a decide request whose signals member is spelled in another letter case
    When typryx answers in time
    Then wardryx reads the caller's own signals followed by typryx's, not typryx's alone

  # @test:TestTwoSignalsKeysDifferingInCaseAreNotSignedAndGoOnUntouched
  Scenario: Two signals members that differ only in case get no signal
    Given a decide request with signals and SIGNALS side by side
    When it passes through the proxy
    Then typryx is not asked, the body goes on untouched, and the decision is counted as not_signed:ambiguous_member

  # @test:TestAnyTwoMembersEqualInLetterCaseGoOnUntouchedOnEveryPath
  Scenario: Any two members equal in letter case leave the body untouched on every path
    Given agent_id, chain_proven, approval_token, run_id or signals written twice in letter cases that wardryx reads as one field
    When the call is signed, cut as truncated, over the arguments cap, or over it only by spaces
    Then wardryx receives the body byte for byte, typryx is not asked, and the decision is counted as not_signed:ambiguous_member

  # @test:TestTwoMembersEqualInLetterCaseInsideTheToolCallGoOnUntouched
  Scenario: Two members equal in letter case inside the tool call leave the body untouched
    Given a tool call with its name, target or arguments twice, or two tool call objects wardryx would merge
    When it passes through the proxy
    Then wardryx receives the body byte for byte and typryx is not asked

  # @test:TestAnAmbiguousBodyWithNoNamedToolCallIsNotCountedAsADecision
  Scenario: An ambiguous body whose tool call has no name is not a decision
    Given a body with two members equal in letter case, or data after it, whose tool call is null or has a blank name
    When it passes through the proxy
    Then it goes on untouched and the decision count does not move

  # @test:TestADecideBodyWithSomethingAfterItGoesOnUntouchedAndIsCounted
  Scenario: A decide body with something after it gets no signal
    Given a decide object followed by more JSON, which wardryx ignores
    When it passes through the proxy
    Then it goes on untouched and is counted as not_signed:trailing_data

  # @test:TestALargeBodyWithTwoMembersEqualInLetterCaseIsRefused
  Scenario: A large body with two members equal in letter case is refused
    Given a body scanned as it arrives, with signals and SIGNALS side by side
    When it reaches the proxy
    Then it is refused with a 413 and never forwarded

  # @test:TestNamesFoldExactlyAsEncodingJSONFoldsThem
  Scenario: The proxy folds member names exactly as wardryx's decoder does
    Given member names spelled with a dotted capital I, a long s, a Kelvin sign, or twice in one spelling
    When each body passes through the proxy
    Then a name encoding/json reads as another field is signed beside it, and one it reads as the same field leaves the body untouched

  # @test:TestKeysInAnyLetterCaseNeverLoseWhatWardryxWouldRead
  Scenario: Member names in any letter case never change what wardryx reads
    Given decide bodies whose member names are flipped to random letter case, 300 seeds
    When each passes through the proxy
    Then wardryx reads the same run id and the same signals as before, plus typryx's one at the end

  # A router write the backend classes reversible_change is signalled as that.
  # Holding it is the policy's job: wardryx's floor holds every tool call nothing
  # grants, and the README recipe for agents that manage network devices writes
  # that floor with reads granted and reversible_change held.

  # @test:TestARouterChangeClassedReversibleIsSignalledAsTheBackendAnsweredIt
  Scenario: A firewall opening classed reversible is signalled as the backend answered it
    Given a backend that classes a firewall opening and a network restart as reversible_change at 0.95, however the call is phrased
    When each passes through the proxy
    Then wardryx receives one signal, reversible_change at 0.95, and the proxy never rewrites the class

  # @test:TestTheNetworkDeviceRecipeHoldsTheFloorAndGrantsOnlyReads
  Scenario: The network-device policy recipe holds every write for a person
    Given the README's recipe for agents that manage network devices
    When its shape is read
    Then the floor and the grant are separate policies on one target, the grant names a trust domain and no write tool, and the signal rule holds reversible_change and an absent signal
