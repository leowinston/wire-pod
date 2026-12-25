const byId = (id) => document.getElementById(id);

// kept so that saving doesn't drop a setting this page doesn't show
let voiceSettings = {};

function option(value, text) {
  const el = document.createElement("option");
  el.value = value;
  el.textContent = text;
  return el;
}

function commandLabel(name) {
  return name.replace(/^intent_/, "").replace(/_extend$/, "").replace(/_/g, " ");
}

function showLimit() {
  byId("limit").disabled = !byId("limitOn").checked;
  byId("limitValue").textContent = byId("limitOn").checked ? byId("limit").value + "%" : "off";
}

async function loadVoice() {
  const response = await fetch("/api/get_voice");
  if (!response.ok) {
    throw new Error(await response.text());
  }
  const data = await response.json();
  const settings = (voiceSettings = data.settings);
  const limit = settings.match_threshold || 0;
  byId("simulatorNote").style.display = data.simulator ? "block" : "none";

  byId("limitOn").checked = limit > 0;
  byId("limit").value = Math.round((limit || data.recommended_threshold) * 100);
  byId("noScore").style.display = data.can_score ? "none" : "block";
  showLimit();

  byId("agentOn").checked = !!settings.agent_enable;
  byId("agentNotReady").style.display = settings.agent_enable && !data.agent_ready ? "block" : "none";

  const speaker = byId("speaker");
  speaker.replaceChildren(option("", "Same as before (decided by the AI provider settings)"));
  for (const name of data.voices) {
    speaker.append(option(name, name === "vector" ? "Vector's own voice" : name === "openai" ? "OpenAI (needs OpenAI as the AI provider)" : name));
  }
  speaker.value = settings.speaker || "";

  byId("commands").replaceChildren(
    ...data.commands.map((name) => {
      const row = document.createElement("p");
      const label = document.createElement("label");
      const choice = document.createElement("select");
      choice.id = choice.name = name;
      label.htmlFor = name;
      label.textContent = commandLabel(name) + ": ";
      choice.append(option("keep", "Keep"), option("agent", "Give to the agent"), option("off", "Off"));
      choice.value = (settings.commands || {})[name] || "keep";
      row.append(label, choice);
      return row;
    })
  );
}

async function saveVoice() {
  const commands = { ...voiceSettings.commands };
  for (const choice of byId("commands").querySelectorAll("select")) {
    commands[choice.name] = choice.value;
  }
  const status = byId("voiceStatus");
  try {
    const response = await fetch("/api/set_voice", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        ...voiceSettings,
        match_threshold: byId("limitOn").checked ? Number(byId("limit").value) / 100 : 0,
        agent_enable: byId("agentOn").checked,
        speaker: byId("speaker").value,
        commands,
      }),
    });
    const message = await response.text();
    if (response.ok) {
      await loadVoice();
    }
    status.textContent = message;
  } catch (error) {
    status.textContent = "Couldn't save: " + error.message;
  }
}

byId("limitOn").addEventListener("change", showLimit);
byId("limit").addEventListener("input", showLimit);
loadVoice().catch((error) => {
  byId("voiceStatus").textContent = "Couldn't load the settings: " + error.message;
});
