package wirepod_ttr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	pb "github.com/digital-dream-labs/api/go/chipperpb"
	"github.com/kercre123/wire-pod/chipper/pkg/logger"
	"github.com/kercre123/wire-pod/chipper/pkg/scripting"
	"github.com/kercre123/wire-pod/chipper/pkg/vars"
	"github.com/kercre123/wire-pod/chipper/pkg/voice/match"
	"github.com/kercre123/wire-pod/chipper/pkg/vtt"
)

const customIntentExecTimeout = 30 * time.Second

type systemIntentResponseStruct struct {
	Status       string `json:"status"`
	ReturnIntent string `json:"returnIntent"`
}

func IntentPass(req interface{}, intentThing string, speechText string, intentParams map[string]string, isParam bool) (interface{}, error) {
	var esn string
	var req1 *vtt.IntentRequest
	var req2 *vtt.IntentGraphRequest
	var isIntentGraph bool
	if str, ok := req.(*vtt.IntentRequest); ok {
		req1 = str
		esn = req1.Device
		isIntentGraph = false
	} else if str, ok := req.(*vtt.IntentGraphRequest); ok {
		req2 = str
		esn = req2.Device
		isIntentGraph = true
	}

	// intercept if not intent graph but intent graph is enabled
	if !isIntentGraph && vars.Config().Knowledge.IntentGraph && intentThing == "intent_system_unmatched" {
		intentThing = "intent_greeting_hello"
	}

	var intentResult pb.IntentResult
	if isParam {
		intentResult = pb.IntentResult{
			QueryText:  speechText,
			Action:     intentThing,
			Parameters: intentParams,
		}
	} else {
		intentResult = pb.IntentResult{
			QueryText: speechText,
			Action:    intentThing,
		}
	}
	logger.LogUI("Intent matched: " + intentThing + ", transcribed text: '" + speechText + "', device: " + esn)
	if isParam {
		logger.LogUI("Parameters sent: " + fmt.Sprint(intentParams))
	}
	intent := pb.IntentResponse{
		IsFinal:      true,
		IntentResult: &intentResult,
	}
	intentGraphSend := pb.IntentGraphResponse{
		ResponseType: pb.IntentGraphMode_INTENT,
		IsFinal:      true,
		IntentResult: &intentResult,
		CommandType:  pb.RobotMode_VOICE_COMMAND.String(),
	}
	if !isIntentGraph {
		if err := req1.Stream.Send(&intent); err != nil {
			return nil, err
		}
		r := &vtt.IntentResponse{
			Intent: &intent,
		}
		logger.Println("Bot " + esn + " Intent Sent: " + intentThing)
		if isParam {
			logger.Println("Bot "+esn+" Parameters Sent:", intentParams)
		} else {
			logger.Println("No Parameters Sent")
		}
		return r, nil
	} else {
		if err := req2.Stream.Send(&intentGraphSend); err != nil {
			return nil, err
		}
		r := &vtt.IntentGraphResponse{
			Intent: &intentGraphSend,
		}
		logger.Println("Bot " + esn + " Intent Sent: " + intentThing)
		if isParam {
			logger.Println("Bot "+esn+" Parameters Sent:", intentParams)
		} else {
			logger.Println("No Parameters Sent")
		}
		return r, nil
	}
}

func customIntentHandler(req interface{}, voiceText string, botSerial string) bool {
	var successMatched bool = false
	if vars.CustomIntentsExist() {
		for _, c := range vars.GetCustomIntents() {
			for _, v := range c.Utterances {
				//if strings.Contains(voiceText, strings.ToLower(strings.TrimSpace(v))) {
				// Check whether the custom sentence is either at the end of the spoken text or space-separated...
				var seekText = strings.ToLower(strings.TrimSpace(v))
				// System intents can also match any utterances (*)
				if (c.IsSystemIntent && strings.HasPrefix(seekText, "*")) || strings.Contains(voiceText, seekText) {
					logger.Println("Bot " + botSerial + " Custom Intent Matched: " + c.Name + " - " + c.Description + " - " + c.Intent)
					var intentParams map[string]string
					var isParam bool = false
					if c.Params.ParamValue != "" {
						logger.Println("Bot " + botSerial + " Custom Intent Parameter: " + c.Params.ParamName + " - " + c.Params.ParamValue)
						intentParams = map[string]string{c.Params.ParamName: c.Params.ParamValue}
						isParam = true
					}

					go func() {
						if c.LuaScript != "" {
							err := scripting.RunLuaScript(botSerial, c.LuaScript)
							if err != nil {
								logger.Println("Error running Lua script: " + err.Error())
							}
						}
					}()

					var args []string
					for _, arg := range c.ExecArgs {
						switch arg {
						case "!botSerial":
							arg = botSerial
						case "!speechText":
							arg = "\"" + voiceText + "\""
						case "!intentName":
							arg = c.Name
						case "!locale":
							arg = vars.Config().STT.Language
						}
						args = append(args, arg)
					}
					var out bytes.Buffer
					if c.Exec != "" {
						logger.Println("Bot " + botSerial + " Executing: " + c.Exec + " " + strings.Join(args, " "))
						ctx, cancel := context.WithTimeout(context.Background(), customIntentExecTimeout)
						customIntentExec := exec.CommandContext(ctx, c.Exec, args...)
						customIntentExec.WaitDelay = 2 * time.Second
						var stderr bytes.Buffer
						customIntentExec.Stdout = &out
						customIntentExec.Stderr = &stderr
						err := customIntentExec.Run()
						cancel()
						if ctx.Err() == context.DeadlineExceeded {
							logger.Println("Bot " + botSerial + " Custom Intent Exec timed out after " + customIntentExecTimeout.String())
						} else if err != nil {
							fmt.Println(fmt.Sprint(err) + ": " + stderr.String())
						}
						logger.Println("Bot " + botSerial + " Custom Intent Exec Output: " + strings.TrimSpace(out.String()))
					}

					if c.IsSystemIntent {
						// A system intent returns its output in json format
						var resp systemIntentResponseStruct
						err := json.Unmarshal(out.Bytes(), &resp)
						if err == nil && resp.Status == "ok" {
							logger.Println("Bot " + botSerial + " System intent parsed and executed successfully")
							IntentPass(req, resp.ReturnIntent, voiceText, intentParams, isParam)
							successMatched = true
						}
					} else {
						IntentPass(req, c.Intent, voiceText, intentParams, isParam)
						successMatched = true
					}
					break
				}
				if successMatched {
					break
				}
			}
			if successMatched {
				break
			}
		}
	}
	return successMatched
}

func pluginFunctionHandler(req interface{}, voiceText string, botSerial string) bool {
	matched := false
	var intent string
	var igr *vtt.IntentGraphRequest
	if str, ok := req.(*vtt.IntentGraphRequest); ok {
		igr = str
	}
	var pluginResponse string
	for num, array := range PluginUtterances {
		array := array
		for _, str := range *array {
			if strings.Contains(voiceText, str) || str == "*" {
				logger.Println("Bot " + botSerial + " matched plugin " + PluginNames[num] + ", executing function")
				var guid string
				var target string
				for _, bot := range vars.GetBotInfo().Robots {
					if bot.Esn == botSerial {
						guid = bot.GUID
						target = bot.IPAddress + ":443"
					}
				}
				intent, pluginResponse = PluginFunctions[num](voiceText, botSerial, guid, target)
				if intent == "" && pluginResponse == "" {
					break
				}
				if intent == "" {
					intent = "intent_imperative_praise"
				}
				logger.Println("Bot " + botSerial + " plugin " + PluginNames[num] + ", response " + pluginResponse)
				if pluginResponse != "" && igr != nil {
					response := &pb.IntentGraphResponse{
						Session:      igr.Session,
						DeviceId:     igr.Device,
						ResponseType: pb.IntentGraphMode_KNOWLEDGE_GRAPH,
						SpokenText:   pluginResponse,
						QueryText:    voiceText,
						IsFinal:      true,
					}
					igr.Stream.Send(response)
				} else if pluginResponse != "" {
					KGSim(botSerial, pluginResponse)
				} else {
					IntentPass(req, intent, voiceText, make(map[string]string), false)
				}
				matched = true
				break
			}
		}
		if matched {
			break
		}
	}
	return matched
}

func ProcessTextAll(req interface{}, voiceText string, intents []vars.JsonIntent, isOpus bool) bool {
	var botSerial string
	var req2 *vtt.IntentRequest
	var req1 *vtt.KnowledgeGraphRequest
	var req3 *vtt.IntentGraphRequest
	if str, ok := req.(*vtt.IntentRequest); ok {
		req2 = str
		botSerial = req2.Device
	} else if str, ok := req.(*vtt.KnowledgeGraphRequest); ok {
		req1 = str
		botSerial = req1.Device
	} else if str, ok := req.(*vtt.IntentGraphRequest); ok {
		req3 = str
		botSerial = req3.Device
	}
	var successMatched bool = false
	// what he hears now goes before what the agent is still doing for him
	endTurn(botSerial)
	voiceText = strings.ToLower(voiceText)
	pluginMatched := pluginFunctionHandler(req, voiceText, botSerial)
	customIntentMatched := customIntentHandler(req, voiceText, botSerial)
	if !customIntentMatched && !pluginMatched {
		logger.Println("Not a custom intent")
		cfg := vars.Config()
		found := match.Decide(voiceText, intents, match.Options{
			Threshold: cfg.Voice.MatchThreshold,
			Commands:  cfg.Voice.Commands,
			Language:  cfg.STT.Language,
		})
		logMatch(botSerial, found)
		if found.Matched {
			if isOpus {
				ParamChecker(req, found.Intent, voiceText, botSerial)
			} else {
				prehistoricParamChecker(req, found.Intent, voiceText)
			}
			successMatched = true
		}
	} else {
		logger.Println("This is a custom intent or plugin!")
		successMatched = true
	}
	return successMatched
}

func logMatch(botSerial string, found match.Result) {
	if found.Intent == "" {
		return
	}
	about := found.Intent + " (" + found.Phrase + ")"
	switch {
	case found.GivenToAgent:
		logger.Println("Bot " + botSerial + " Intent " + about + " is set to go to the agent")
	case found.Exact:
		logger.Println("Bot " + botSerial + " Perfect match for intent " + about)
	case found.Matched && found.Score == 0:
		logger.Println("Bot " + botSerial + " Partial match for intent " + about)
	case found.Matched:
		logger.Println("Bot " + botSerial + " Partial match for intent " + about + fmt.Sprintf(", score %.2f", found.Score))
	default:
		logger.Println("Bot " + botSerial + " Closest intent was " + about + fmt.Sprintf(", score %.2f is under the limit", found.Score))
	}
}

func KnowledgeGraphResponseIG(req *vtt.IntentGraphRequest, spokenText string, queryText string) error {
	intentResult := pb.IntentResult{
		QueryText: queryText,
		Action:    "intent_knowledge_response_extend_bypass",
	}

	intentGraphSend := pb.IntentGraphResponse{
		ResponseType: pb.IntentGraphMode_KNOWLEDGE_GRAPH,
		IsFinal:      true,
		IntentResult: &intentResult,
		SpokenText:   spokenText,
		QueryText:    queryText,
		CommandType:  pb.RobotMode_VOICE_COMMAND.String(),
	}
	
	if err := req.Stream.Send(&intentGraphSend); err != nil {
		return err
	}
	return nil
}
